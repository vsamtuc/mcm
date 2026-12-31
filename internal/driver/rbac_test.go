package driver

import (
	"encoding/json"
	"testing"

	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestRolePolicy(t *testing.T) {
	reg, err := New(Namespace{}, KubernetesCredentials{}, Role{}, RoleBinding{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Provisioners.Close()
	p := resource.ProvisionerRecord{
		ID: 2, Type: KubernetesType, Spec: []byte(`{"server":"https://cluster.invalid","token":"fake"}`),
	}
	set := resource.ResourceSet{
		OwnerType: resource.OwnerTypeStudent, ProvisionerID: p.ID,
		Dependencies: resource.Bindings{"namespace": 1},
	}
	for _, raw := range []string{
		`{}`,
		`{"name":"test","rules":[]}`,
		`{"name":"../other","rules":[{"apiGroups":[""],"resources":["pods"],"verbs":["get"]}]}`,
		`{"name":"test","rules":[{"apiGroups":[""],"verbs":["get"]}]}`,
		`{"name":"test","rules":[{"apiGroups":[""],"resources":["pods"],"verbs":[""]}]}`,
		`{"name":"test","rules":[{"nonResourceURLs":["*"],"verbs":["get"]}]}`,
		`{"name":"test","limit":2,"rules":[{"apiGroups":[""],"resources":["pods"],"verbs":["get"]}]}`,
	} {
		set.Spec = []byte(raw)
		if reg.ValidateSet(t.Context(), Role{}, set, p) == nil {
			t.Fatal("accepted", raw)
		}
	}
	set.Spec = []byte(`{"name":"reader","rules":[{"apiGroups":[""],"resources":["pods"],"verbs":["get"],"resourceNames":["app"]}]}`)
	if err = reg.ValidateSet(t.Context(), Role{}, set, p); err != nil {
		t.Fatal(err)
	}
	set.Dependencies = resource.Bindings{"role": 1, "credentials": 2}
	for _, raw := range []string{`{"username":"someone"}`, `{"role":"admin"}`, `{"limit":2}`} {
		set.Spec = json.RawMessage(raw)
		if reg.ValidateSet(t.Context(), RoleBinding{}, set, p) == nil {
			t.Fatal("accepted", raw)
		}
	}
	set.Spec = []byte("{}")
	delete(set.Dependencies, "credentials")
	if reg.ValidateSet(t.Context(), RoleBinding{}, set, p) == nil {
		t.Fatal("missing credentials")
	}
}

func TestRoleBindingAccessChecks(t *testing.T) {
	role := kubeObject{Kind: "Role", Rules: []policyRule{{Verbs: []string{"list"}}}}
	changed := kubeObject{Kind: "Role", Rules: []policyRule{{Verbs: []string{"*"}}}}
	if sameAccess(changed, role) {
		t.Fatal("accepted changed role")
	}
	binding := kubeObject{
		Kind: "RoleBinding", RoleRef: &rbacReference{Kind: "Role", Name: "reader"},
		Subjects: []rbacReference{{Kind: "User", Name: "mcm:alice"}},
	}
	changed = binding
	changed.Subjects = []rbacReference{{Kind: "User", Name: "mcm:bob"}}
	if sameAccess(changed, binding) {
		t.Fatal("accepted wrong subject")
	}
	changed = binding
	changed.RoleRef = &rbacReference{Kind: "ClusterRole", Name: "reader"}
	if sameAccess(changed, binding) {
		t.Fatal("accepted cluster role")
	}
}
