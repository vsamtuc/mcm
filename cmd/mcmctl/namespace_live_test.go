//go:build mcm_kubernetes_live

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/auth/devel"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/internal/transit"
	api "github.com/vsamtuc/mcm/internal/transport/http"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// This opt-in test creates and releases one real namespace. Use a disposable
// cluster identity. The course and encrypted provisioner exist only in memory.
func TestNamespaceLive(t *testing.T) {
	var vault service.SecretCipher
	create := "provisioner create kubernetes-local test"
	if os.Getenv("MCM_TEST_LOCAL_NAMESPACE") != "1" {
		file := os.Getenv("MCM_TEST_CLUSTER_SPEC")
		if file == "" {
			t.Skip("requires explicit local namespace test or MCM_TEST_CLUSTER_SPEC and Transit")
		}
		client, err := transit.NewWithIdentity(
			os.Getenv("MCM_BAO_ADDR"),
			os.Getenv("MCM_BAO_KEY"),
			os.Getenv("MCM_BAO_TOKEN_FILE"),
			os.Getenv("MCM_BAO_JWT_ROLE"),
			os.Getenv("MCM_BAO_CA_FILE"),
		)
		if err != nil {
			t.Fatal(err)
		}
		vault = client
		create = "provisioner create kubernetes test --spec " + file
	}
	code := "test" + uuid.NewString()[:8]
	st, svc, call := liveCluster(t, vault, create, code, "student")
	call("professor", "resource create-set 2 --owner student --provisioner 2")
	call("student", "resource acquire 1")
	item, err := st.GetResource(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var spec struct{ Name string }
	if json.Unmarshal(item.Spec, &spec) != nil || spec.Name != code+"-s-student" {
		t.Fatal("unexpected namespace name")
	}
	t.Log("test namespace", spec.Name)
	if err = svc.ProcessResource(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call("student", "resource grants"), spec.Name) {
		t.Error("missing namespace in grant list")
	}
	call("student", "resource release 1 --yes")
	for range 45 {
		if err = svc.ProcessResource(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if _, err = st.GetResource(t.Context(), 1); err == resource.ErrNotFound {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("namespace deletion not confirmed")
}

func liveCluster(
	t *testing.T, vault service.SecretCipher, create, code, student string,
) (*memory.Store, *service.Service, func(string, string) string) {
	st := memory.New()
	registry, err := driver.New(
		driver.Demo{}, driver.Namespace{}, driver.KubernetesCredentials{},
		driver.Role{}, driver.RoleBinding{},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.Provisioners.Close() })
	if err = registry.Sync(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(st, nil, registry).WithSecrets(vault)
	mux, err := api.NewMux(nil, svc, api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(devel.New(devel.Config{}).Wrap(mux))
	t.Cleanup(server.Close)
	t.Setenv("MCM_COURSE", code)
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_TOKEN", "")
	call := func(role, command string) string {
		t.Helper()
		username := role
		if role == "student" {
			username = student
		}
		t.Setenv("MCM_DEV_USER", "sub="+role+"&username="+username+"&roles="+role)
		var out bytes.Buffer
		if err := run(t.Context(), strings.Fields(command), &out, io.Discard); err != nil {
			t.Fatal(command, err)
		}
		return out.String()
	}
	call("admin", create)
	var detail resource.ProvisionerDetail
	if json.Unmarshal([]byte(call("admin", "--json provisioner get 2")), &detail) != nil {
		t.Fatal("invalid provisioner response")
	}
	if (detail.Type == driver.LocalKubernetesType) != (detail.Spec != nil) {
		t.Fatal("only local Kubernetes settings should be visible")
	}
	call("admin", "provisioner health 2")

	call("professor", "course create --code "+code+
		" --title Test --term Fall --deadline "+
		time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	call("student", "enroll")
	return st, svc, call
}
