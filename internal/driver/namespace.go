package driver

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/naming"
	"github.com/vsamtuc/mcm/pkg/resource"
)

const (
	namespacesPath = "/api/v1/namespaces"
	ownerLabel     = "mcm.vsamtuc.org/grant"
)

type Namespace struct{}

type namespaceSet struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"minimum=1,default=1,description=Maximum namespaces per owner"`
	Prefix string `json:"prefix,omitempty" jsonschema:"minLength=1,maxLength=12,pattern=^[a-z][a-z0-9]*$,description=Optional lab prefix after the course code"`
}

type namespaceSpec struct {
	Name  string `json:"name" jsonschema:"maxLength=63,pattern=^[a-z]([a-z0-9-]*[a-z0-9])?$"`
	Claim string `json:"claim" jsonschema:"format=uuid"`
}

func (Namespace) Class() resource.ResourceClass {
	return resource.ResourceClass{
		Name:    "kubernetes-namespace",
		Version: "v1",
		Description: "Kubernetes namespace. Release deletes the namespace and its contents. " +
			"Access permissions are managed separately.",
		OwnerTypes: []resource.ResourceOwnerType{
			resource.OwnerTypeTeam,
			resource.OwnerTypeStudent,
			resource.OwnerTypeStudentInTeam,
		},
		ProvisionerTypes: []string{KubernetesType, LocalKubernetesType},
	}
}

func (Namespace) Schemas() Schemas {
	return Schemas{
		SetSpec:        schemaFor[namespaceSet](),
		ResourceSpec:   schemaFor[namespaceSpec](),
		ResourceStatus: schemaFor[objectStatus](),
	}
}

func (Namespace) ValidateSet(context.Context, resource.ResourceSet) error { return nil }

func (Namespace) BuildSpec(_ context.Context, in SpecInput) (json.RawMessage, error) {
	var seed namespaceSet
	if json.Unmarshal(in.Set.Spec, &seed) != nil ||
		in.ClaimID == "" ||
		(in.Team == nil && in.Student == nil) {
		return nil, resource.ErrConfiguration
	}
	if _, err := uuid.Parse(in.ClaimID); err != nil {
		return nil, resource.ErrConfiguration
	}
	var team, student string
	if in.Team != nil {
		team = naming.Component(in.Team.Name, "team-"+strconv.FormatInt(in.Team.ID, 10))
	}
	if in.Student != nil {
		student = naming.Component(in.Student.Username, "student-"+strconv.FormatInt(in.Student.ID, 10))
	}
	name := naming.ResourceName(in.Course.Code, seed.Prefix, team, student, in.TakenNames)
	return json.Marshal(namespaceSpec{Name: name, Claim: in.ClaimID})
}

func (Namespace) Apply(ctx context.Context, in OperationInput) (Result, error) {
	return namespaceStep(ctx, in, false)
}

func (Namespace) Delete(ctx context.Context, in OperationInput) (Result, error) {
	return namespaceStep(ctx, in, true)
}

func namespaceStep(ctx context.Context, in OperationInput, remove bool) (Result, error) {
	c, ok := in.Provisioner.(*cluster)
	var spec namespaceSpec
	if !ok ||
		json.Unmarshal(in.Resource.Spec, &spec) != nil ||
		!naming.ValidLabel(spec.Name) ||
		strings.HasPrefix(spec.Name, "kube-") ||
		spec.Claim == "" {
		return Result{}, resource.ErrConfiguration
	}
	manifest := kubeObject{APIVersion: "v1", Kind: "Namespace"}
	manifest.Metadata.Name = spec.Name
	return c.objectStep(ctx, in, namespacesPath, manifest, spec.Claim, remove)
}
