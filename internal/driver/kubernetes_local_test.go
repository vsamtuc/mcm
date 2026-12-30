package driver

import (
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestLocalKubernetesIdentity(t *testing.T) {
	dir := t.TempDir()
	factory := LocalKubernetesFactory{directory: dir}
	pool, err := NewProvisioners(factory)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx := t.Context()
	p := resource.ProvisionerRecord{
		ID:   3,
		Name: "local",
		Type: LocalKubernetesType,
		Spec: []byte("{}"),
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	if len(pool.Types()) != 0 || !errors.Is(pool.ValidateSpec(p.Type, p.Spec), resource.ErrUnavailable) {
		t.Fatal("local type offered outside Kubernetes")
	}
	if !errors.Is(pool.Health(ctx, p), resource.ErrUnhealthy) {
		t.Fatal("existing provisioner healthy outside Kubernetes")
	}
	seen := make(chan string, 2)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Authorization")
		w.Write([]byte(`{"gitVersion":"v1.32.0"}`))
	}))
	defer srv.Close()
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", host)
	t.Setenv("KUBERNETES_SERVICE_PORT", port)
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("token", "first")
	if pool.Available(p.Type) {
		t.Fatal("available without a CA")
	}
	write("ca.crt", string(pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: srv.Certificate().Raw,
	})))
	if len(pool.Types()) != 1 || pool.ValidateSpec(p.Type, p.Spec) != nil {
		t.Fatal("missing local type")
	}
	for _, bad := range []string{
		`{"server":"https://other"}`,
		`{"token":"private"}`,
		`{"path":"/tmp/other"}`,
	} {
		if pool.ValidateSpec(p.Type, []byte(bad)) == nil {
			t.Fatal("local config override accepted")
		}
	}
	for _, token := range []string{"first", "rotated"} {
		write("token", token+"\n")
		if err := pool.Health(ctx, p); err != nil {
			t.Fatal(err)
		}
		if got := <-seen; got != "Bearer "+token {
			t.Fatal("cached stale token")
		}
	}
	write("token", "")
	if pool.Health(ctx, p) == nil {
		t.Fatal("reused token after removal")
	}
}
