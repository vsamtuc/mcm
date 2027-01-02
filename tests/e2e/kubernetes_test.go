package e2e

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

func (r *run) object(kind, name, ns string, present bool) {
	r.t.Helper()
	args := []string{"--context", r.observer, "--request-timeout=10s", "get", kind, name, "--ignore-not-found", "-o", "name"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	eventually(r.t, fmt.Sprintf("%s/%s present=%t", kind, name, present), func() bool {
		out, err := r.command("kubectl", args...)
		if err != nil {
			r.t.Fatalf("observer could not read %s/%s (%v)", kind, name, err)
		}
		return (len(strings.TrimSpace(string(out))) > 0) == present
	})
}

func (r *run) namespace(who, scope string) string {
	ns := r.acquire(who, scope).PublicName
	r.namespaces = append(r.namespaces, ns)
	r.object("namespace", ns, "", true)
	role := r.acquire(who, scope+"-role")
	r.object("role", role.PublicName, ns, true)
	return ns
}

func (r *run) bind(who, scope, ns string) resource.Grant {
	grant := r.acquire(who, scope+"-binding")
	r.object("rolebinding", grant.PublicName, ns, true)
	return grant
}

type studentClient struct {
	who, server string
	http        *http.Client
}

// Read only the embedded certificate material. Never execute plugins or
// persist a student's kubeconfig on the test host.
func (r *run) client(who string, g resource.Grant) studentClient {
	var cfg struct {
		Clusters []struct {
			Cluster struct {
				Server string
				CA     []byte `json:"certificate-authority-data"`
			}
		}
		Users []struct {
			User struct {
				Certificate []byte `json:"client-certificate-data"`
				Key         []byte `json:"client-key-data"`
			}
		}
	}
	r.cli(who, &cfg, "resource", "kubeconfig", fmt.Sprint(g.ID))
	if len(cfg.Clusters) != 1 || len(cfg.Users) != 1 {
		r.t.Fatal("unexpected kubeconfig structure")
	}
	cluster, user := cfg.Clusters[0].Cluster, cfg.Users[0].User
	roots := x509.NewCertPool()
	pair, err := tls.X509KeyPair(user.Certificate, user.Key)
	if err != nil || pair.Leaf == nil || pair.Leaf.Subject.CommonName != "mcm:"+r.users[who].Username ||
		!strings.HasPrefix(cluster.Server, "https://") || !roots.AppendCertsFromPEM(cluster.CA) {
		r.t.Fatal("invalid cluster or student certificate for", who)
	}
	client := &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12,
		}}}
	r.t.Cleanup(client.CloseIdleConnections)
	return studentClient{who, strings.TrimRight(cluster.Server, "/"), client}
}

func (c studentClient) access(t *testing.T, ns string, allowed bool) {
	t.Helper()
	want := http.StatusForbidden
	if allowed {
		want = http.StatusOK
	}
	eventually(t, fmt.Sprintf("%s listing pods in %s to return HTTP %d", c.who, ns, want), func() bool {
		resp, err := c.http.Get(c.server + "/api/v1/namespaces/" + ns + "/pods?limit=1")
		if err != nil {
			t.Fatal("student Kubernetes request failed for", c.who)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("unexpected Kubernetes HTTP %d for %s", resp.StatusCode, c.who)
		}
		return resp.StatusCode == want
	})
}
