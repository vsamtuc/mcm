//go:build mcm_kubernetes_live

package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/internal/transit"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// Opt-in only. Issues a real, short-lived certificate for a unique test identity.
func TestCertificateLive(t *testing.T) {
	if os.Getenv("MCM_TEST_LOCAL_CERTIFICATE") != "1" {
		t.Skip("requires explicit local CSR test and Transit")
	}
	st, svc, call, code, end := certificateCluster(t)
	var original string
	for id := int64(1); id <= 2; id++ {
		call("student", "resource acquire 1 1")
		func() {
			defer func() {
				call("student", fmt.Sprintf("resource release 1 %d --yes", id))
				if err := svc.ProcessResource(t.Context(), id); err != nil {
					t.Error("release", err)
				}
				if _, err := st.GetResource(t.Context(), id); err != resource.ErrNotFound {
					t.Error("grant survived")
				}
			}()
			for range 25 {
				if err := svc.ProcessResource(t.Context(), id); err != nil {
					t.Fatal("issuance", err)
				}
				r, err := st.GetResource(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				if r.Phase == resource.Active {
					break
				}
				time.Sleep(time.Second)
			}
			cfg := call("student", fmt.Sprintf("resource kubeconfig 1 %d", id))
			if id == 1 {
				original = cfg
				checkIdentity(t, cfg, "mcm:"+code, end)
			} else if original != cfg {
				t.Fatal("reacquisition changed kubeconfig")
			}
			if cfg != call("admin", fmt.Sprintf("resource kubeconfig 1 %d", id)) {
				t.Error("admin kubeconfig mismatch")
			}
		}()
	}
}

func checkIdentity(t *testing.T, cfg, username string, end time.Time) (*http.Client, string) {
	var config struct {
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
	if json.Unmarshal([]byte(cfg), &config) != nil || len(config.Clusters) != 1 || len(config.Users) != 1 {
		t.Fatal("invalid kubeconfig")
	}
	target, identity := config.Clusters[0].Cluster, config.Users[0].User
	if server := os.Getenv("MCM_TEST_CLIENT_SERVER"); server != "" && target.Server != server {
		t.Fatal("wrong client endpoint")
	}
	pair, err := tls.X509KeyPair(identity.Certificate, identity.Key)
	if err != nil || pair.Leaf == nil || pair.Leaf.NotAfter.After(end) {
		t.Fatal("invalid client pair or expiry")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(target.CA) {
		t.Fatal("invalid API server CA")
	}
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12,
	}}}
	t.Cleanup(client.CloseIdleConnections)
	path := "/apis/authentication.k8s.io/v1/selfsubjectreviews"
	body := strings.NewReader(`{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview"}`)
	resp, err := client.Post(target.Server+path, "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var review struct {
		Status struct{ UserInfo struct{ Username string } }
	}
	if json.NewDecoder(resp.Body).Decode(&review) != nil || review.Status.UserInfo.Username != username {
		t.Fatal("unexpected authenticated user", resp.Status)
	}
	t.Log("verified identity", username, "expires", pair.Leaf.NotAfter)
	return &client, target.Server
}

func certificateCluster(t *testing.T) (*memory.Store, *service.Service, func(string, string) string, string, time.Time) {
	vault, err := transit.NewWithIdentity(
		os.Getenv("MCM_BAO_ADDR"), os.Getenv("MCM_BAO_KEY"), os.Getenv("MCM_BAO_TOKEN_FILE"),
		os.Getenv("MCM_BAO_JWT_ROLE"), os.Getenv("MCM_BAO_CA_FILE"),
	)
	if err != nil {
		t.Fatal(err)
	}
	code := "test" + uuid.NewString()[:8]
	file := t.TempDir() + "/options.json"
	options, err := json.Marshal(driver.CertificateOptions{
		Approve: true, ClientServer: os.Getenv("MCM_TEST_CLIENT_SERVER"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, options, 0600); err != nil {
		t.Fatal(err)
	}
	st, svc, call := liveCluster(t, vault, "provisioner create kubernetes-local test --spec "+file, code, code)
	end := time.Now().UTC().Add(20 * time.Minute)
	call("professor", "resource create-set 1 3 --owner student --provisioner 2 --expires-at "+end.Format(time.RFC3339))
	return st, svc, call, code, end
}
