//go:build mcm_kubernetes_live

package main

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

// Use an isolated Minikube cluster. The test creates a short-lived real
// identity, two namespaces, and permission to list pods within each.
func TestRBACLive(t *testing.T) {
	if os.Getenv("MCM_TEST_LOCAL_RBAC") != "1" {
		t.Skip("requires explicit local RBAC test and Transit")
	}
	st, svc, call, code, end := certificateCluster(t)
	ctx := t.Context()
	file := t.TempDir() + "/role.json"
	rule := `{"name":"pod-reader","rules":[{"apiGroups":[""],"resources":["pods"],"verbs":["list"]}]}`
	if err := os.WriteFile(file, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		call("professor", "resource release-all 1 --yes")
		for range 45 {
			pending := false
			for id := int64(7); id >= 1; id-- {
				if _, err := st.GetResource(ctx, id); err == resource.ErrNotFound {
					continue
				}
				pending = true
				if err := svc.ProcessResource(ctx, id); err != nil {
					t.Error("cleanup", id, err)
				}
			}
			if !pending {
				return
			}
			time.Sleep(time.Second)
		}
		t.Error("test grants survived")
	}()
	acquire := func(id int64) string {
		t.Helper()
		call("student", fmt.Sprintf("resource acquire 1 %d", id))
		for range 12 {
			if err := svc.ProcessResource(ctx, id); err != nil {
				t.Fatal("apply", id, err)
			}
			r, err := st.GetResource(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if r.Phase == resource.Active {
				return r.PublicName()
			}
			time.Sleep(time.Second)
		}
		t.Fatal("pending", id)
		return ""
	}
	acquire(1)
	cfg := call("student", "resource kubeconfig 1 1")
	client, server := checkIdentity(t, cfg, "mcm:"+code, end)
	checkAccess := func(ns string, want int) {
		t.Helper()
		var status int
		for range 20 {
			resp, err := client.Get(server + "/api/v1/namespaces/" + ns + "/pods")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			status = resp.StatusCode
			if status == want {
				t.Log(ns, status)
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("%s returned %d, want %d", ns, status, want)
	}
	create := func(owner, binding string, nsID int64) string {
		t.Helper()
		call("professor", "resource create-set 1 2 --provisioner 2 --owner "+owner)
		call("professor", fmt.Sprintf(
			"resource create-set 1 4 --provisioner 2 --owner %s --spec %s --depends namespace=%d",
			owner, file, nsID))
		call("professor", fmt.Sprintf(
			"resource create-set 1 5 --provisioner 2 --owner %s --depends role=%d --depends credentials=1",
			binding, nsID+1))
		ns := acquire(nsID)
		acquire(nsID + 1)
		checkAccess(ns, http.StatusForbidden)
		acquire(nsID + 2)
		checkAccess(ns, http.StatusOK)
		return ns
	}
	personal := create("student", "student", 2)
	call("student", "team create 1 dragons")
	call("student", "team ready 1 1")
	shared := create("team", "student-in-team", 5)
	call("student", "resource release 1 7 --yes")
	if err := svc.ProcessResource(ctx, 7); err != nil {
		t.Fatal(err)
	}
	checkAccess(shared, http.StatusForbidden)
	checkAccess(personal, http.StatusOK)
}
