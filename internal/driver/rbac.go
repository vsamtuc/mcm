package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/naming"
	"github.com/vsamtuc/mcm/pkg/resource"
)

const (
	rbacGroup   = "rbac.authorization.k8s.io"
	rbacVersion = rbacGroup + "/v1"
	roleClass   = "kubernetes-role"
)

type Role struct{}
type RoleBinding struct{}

type policyRule struct {
	APIGroups     []string `json:"apiGroups" jsonschema:"minItems=1,description=Leave an entry empty for the core API group"`
	Resources     []string `json:"resources" jsonschema:"minItems=1,pattern=.*\\S.*,description=Resource kinds such as pods"`
	Verbs         []string `json:"verbs" jsonschema:"minItems=1,pattern=.*\\S.*,description=Allowed operations such as get and list"`
	ResourceNames []string `json:"resourceNames,omitempty" jsonschema:"pattern=.*\\S.*,description=Optionally restrict access to named resources"`
}

type roleSet struct {
	Limit int          `json:"limit,omitempty" jsonschema:"minimum=1,maximum=1,default=1"`
	Name  string       `json:"name" jsonschema:"description=Lowercase role name starting with a letter,maxLength=63,pattern=^[a-z]([a-z0-9-]*[a-z0-9])?$"`
	Rules []policyRule `json:"rules" jsonschema:"minItems=1"`
}

type bindingSet struct {
	Limit int `json:"limit,omitempty" jsonschema:"minimum=1,maximum=1,default=1"`
}

type roleSpec struct {
	Namespace string       `json:"namespace"`
	Name      string       `json:"name"`
	Claim     string       `json:"claim" jsonschema:"format=uuid"`
	Rules     []policyRule `json:"rules"`
}

type bindingSpec struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Claim     string `json:"claim" jsonschema:"format=uuid"`
	Role      string `json:"role"`
	Username  string `json:"username"`
}

type rbacReference struct {
	APIGroup string `json:"apiGroup"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
}

func (Role) Class() resource.ResourceClass {
	return resource.ResourceClass{
		Name: roleClass, Version: "v1",
		Description: "Create a named Role in the owner's namespace. " +
			"Use a unique lowercase role name and Kubernetes resource rules.",
		OwnerTypes:       []resource.ResourceOwnerType{resource.OwnerTypeStudent, resource.OwnerTypeTeam},
		ProvisionerTypes: []string{KubernetesType, LocalKubernetesType},
		Dependencies: map[string]resource.DependencyType{
			"namespace": {
				Class: "kubernetes-namespace", Version: "v1", Required: true, SameProvisioner: true,
				Owners: map[resource.ResourceOwnerType]resource.ResourceOwnerType{
					resource.OwnerTypeStudent: resource.OwnerTypeStudent,
					resource.OwnerTypeTeam:    resource.OwnerTypeTeam,
				},
			},
		},
	}
}

func (RoleBinding) Class() resource.ResourceClass {
	return resource.ResourceClass{
		Name: "kubernetes-rolebinding", Version: "v1",
		Description:      "Bind the student's Kubernetes identity to a Role in their personal or team namespace.",
		OwnerTypes:       []resource.ResourceOwnerType{resource.OwnerTypeStudent, resource.OwnerTypeStudentInTeam},
		ProvisionerTypes: []string{KubernetesType, LocalKubernetesType},
		Dependencies: map[string]resource.DependencyType{
			"role": {
				Class: roleClass, Version: "v1", Required: true, SameProvisioner: true,
				Owners: map[resource.ResourceOwnerType]resource.ResourceOwnerType{
					resource.OwnerTypeStudent:       resource.OwnerTypeStudent,
					resource.OwnerTypeStudentInTeam: resource.OwnerTypeTeam,
				},
			},
			"credentials": {
				Class: CredentialsClass, Version: "v1", Required: true, SameProvisioner: true,
				Owner: resource.OwnerTypeStudent,
			},
		},
	}
}

func (Role) Schemas() Schemas {
	return Schemas{
		SetSpec:        schemaFor[roleSet](),
		ResourceSpec:   schemaFor[roleSpec](),
		ResourceStatus: schemaFor[objectStatus](),
	}
}

func (RoleBinding) Schemas() Schemas {
	return Schemas{
		SetSpec:        schemaFor[bindingSet](),
		ResourceSpec:   schemaFor[bindingSpec](),
		ResourceStatus: schemaFor[objectStatus](),
	}
}

func (RoleBinding) ValidateSet(context.Context, resource.ResourceSet) error { return nil }

func (Role) ValidateSet(_ context.Context, set resource.ResourceSet) error {
	var seed roleSet
	if json.Unmarshal(set.Spec, &seed) != nil || !naming.ValidLabel(seed.Name) || len(seed.Rules) == 0 {
		return resource.ErrConfiguration
	}
	for _, rule := range seed.Rules {
		if len(rule.APIGroups) == 0 || len(rule.Resources) == 0 || len(rule.Verbs) == 0 {
			return resource.ErrConfiguration
		}
		for _, values := range [][]string{rule.Resources, rule.Verbs, rule.ResourceNames} {
			for _, value := range values {
				if strings.TrimSpace(value) == "" {
					return resource.ErrConfiguration
				}
			}
		}
	}
	return nil
}

func (Role) BuildSpec(_ context.Context, in SpecInput) (json.RawMessage, error) {
	var ns namespaceSpec
	var seed roleSet
	if json.Unmarshal(in.Dependencies["namespace"].Spec, &ns) != nil ||
		!naming.ValidLabel(ns.Name) || json.Unmarshal(in.Set.Spec, &seed) != nil {
		return nil, resource.ErrConfiguration
	}
	return json.Marshal(roleSpec{
		Namespace: ns.Name, Name: seed.Name, Claim: in.ClaimID, Rules: seed.Rules,
	})
}

func (RoleBinding) BuildSpec(_ context.Context, in SpecInput) (json.RawMessage, error) {
	var role roleSpec
	var cert certificateSpec
	credentials := in.Dependencies["credentials"]
	if in.Student == nil || credentials.OwnerID != in.Student.ID ||
		json.Unmarshal(credentials.Spec, &cert) != nil ||
		cert.Username != "mcm:"+in.Student.Username ||
		json.Unmarshal(in.Dependencies["role"].Spec, &role) != nil {
		return nil, resource.ErrConfiguration
	}
	// The grant ID distinguishes bindings even for overlapping sets.
	user := naming.Component(in.Student.Username, "student")
	name := role.Name + "-" + user
	suffix := "-" + strconv.FormatInt(in.ResourceID, 10)
	name = strings.TrimRight(name[:min(len(name), 63-len(suffix))], "-") + suffix
	return json.Marshal(bindingSpec{
		Namespace: role.Namespace, Role: role.Name, Username: cert.Username,
		Name: name, Claim: in.ClaimID,
	})
}

func rolePath(namespace string) string {
	return "/apis/" + rbacVersion + "/namespaces/" + namespace + "/roles"
}

// Recheck the live parent before granting access. An operator could have
// replaced the namespace or edited the Role since the original apply.
func (c *cluster) checkParent(
	ctx context.Context, path, claim string, parent resource.Resource, expected kubeObject,
) error {
	var status objectStatus
	if json.Unmarshal(parent.Status, &status) != nil || status.UID == "" || claim == "" {
		return resource.ErrPrerequisite
	}
	var obj kubeObject
	code, err := c.request(ctx, http.MethodGet, path, nil, &obj)
	if err != nil {
		return err
	}
	if code != http.StatusOK || obj.Metadata.DeletionTimestamp != "" ||
		obj.Metadata.UID != status.UID || obj.Metadata.Labels[ownerLabel] != claim ||
		!sameAccess(obj, expected) {
		return resource.ErrPrerequisite
	}
	return nil
}

func sameAccess(actual, want kubeObject) bool {
	if want.Kind == "RoleBinding" {
		return actual.RoleRef != nil && *actual.RoleRef == *want.RoleRef && slices.Equal(actual.Subjects, want.Subjects)
	}
	if want.Kind != "Role" {
		return true
	}
	return slices.EqualFunc(actual.Rules, want.Rules, func(a, b policyRule) bool {
		return slices.Equal(a.APIGroups, b.APIGroups) && slices.Equal(a.Resources, b.Resources) &&
			slices.Equal(a.Verbs, b.Verbs) && slices.Equal(a.ResourceNames, b.ResourceNames)
	})
}

func (Role) Apply(ctx context.Context, in OperationInput) (Result, error) {
	return roleStep(ctx, in, false)
}

func (Role) Delete(ctx context.Context, in OperationInput) (Result, error) {
	return roleStep(ctx, in, true)
}

func roleStep(ctx context.Context, in OperationInput, remove bool) (Result, error) {
	c, ok := in.Provisioner.(*cluster)
	var spec roleSpec
	if !ok || json.Unmarshal(in.Resource.Spec, &spec) != nil ||
		!naming.ValidLabel(spec.Name) ||
		!naming.ValidLabel(spec.Namespace) || uuid.Validate(spec.Claim) != nil {
		return Result{}, resource.ErrConfiguration
	}
	if !remove {
		parent := in.Dependencies["namespace"]
		var ns namespaceSpec
		if json.Unmarshal(parent.Spec, &ns) != nil || ns.Name != spec.Namespace {
			return Result{}, resource.ErrPrerequisite
		}
		if err := c.checkParent(ctx, namespacesPath+"/"+ns.Name, ns.Claim, parent, kubeObject{}); err != nil {
			return Result{}, err
		}
	}
	manifest := kubeObject{APIVersion: rbacVersion, Kind: "Role", Rules: spec.Rules}
	manifest.Metadata.Name = spec.Name
	manifest.Metadata.Namespace = spec.Namespace
	return c.objectStep(ctx, in, rolePath(spec.Namespace), manifest, spec.Claim, remove)
}

func (RoleBinding) Apply(ctx context.Context, in OperationInput) (Result, error) {
	return bindingStep(ctx, in, false)
}

func (RoleBinding) Delete(ctx context.Context, in OperationInput) (Result, error) {
	return bindingStep(ctx, in, true)
}

func bindingStep(ctx context.Context, in OperationInput, remove bool) (Result, error) {
	c, ok := in.Provisioner.(*cluster)
	var spec bindingSpec
	if !ok || json.Unmarshal(in.Resource.Spec, &spec) != nil ||
		!naming.ValidLabel(spec.Name) ||
		!naming.ValidLabel(spec.Namespace) || !naming.ValidLabel(spec.Role) ||
		!strings.HasPrefix(spec.Username, "mcm:") || uuid.Validate(spec.Claim) != nil {
		return Result{}, resource.ErrConfiguration
	}
	if !remove {
		parent := in.Dependencies["role"]
		var role roleSpec
		if json.Unmarshal(parent.Spec, &role) != nil || role.Name != spec.Role || role.Namespace != spec.Namespace ||
			!CertificateExpiry(in.Dependencies["credentials"].Status).After(time.Now()) {
			return Result{}, resource.ErrPrerequisite
		}
		path := rolePath(role.Namespace) + "/" + role.Name
		expected := kubeObject{Kind: "Role", Rules: role.Rules}
		if err := c.checkParent(ctx, path, role.Claim, parent, expected); err != nil {
			return Result{}, err
		}
	}
	manifest := kubeObject{
		APIVersion: rbacVersion, Kind: "RoleBinding",
		Subjects: []rbacReference{{APIGroup: rbacGroup, Kind: "User", Name: spec.Username}},
		RoleRef:  &rbacReference{APIGroup: rbacGroup, Kind: "Role", Name: spec.Role},
	}
	manifest.Metadata.Name = spec.Name
	manifest.Metadata.Namespace = spec.Namespace
	path := fmt.Sprintf("/apis/%s/namespaces/%s/rolebindings", rbacVersion, spec.Namespace)
	return c.objectStep(ctx, in, path, manifest, spec.Claim, remove)
}
