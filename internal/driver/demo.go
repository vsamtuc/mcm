package driver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

// Demo simulates a grant without contacting an infrastructure provider.
type Demo struct{}

type demoSecrets struct {
	Password string `json:"password" jsonschema:"minLength=16"`
}
type demoSet struct {
	Credential bool   `json:"credential,omitempty" jsonschema:"description=Generate a demonstration password using encrypted storage"`
	Limit      int    `json:"limit,omitempty" jsonschema:"minimum=1,default=1,description=Maximum grants per owner"`
	Prefix     string `json:"prefix,omitempty" jsonschema:"minLength=1,maxLength=40,description=Generated name prefix"`
	Deferred   bool   `json:"deferred,omitempty" jsonschema:"description=Simulate asynchronous apply and deletion"`
}
type demoSpec struct {
	Credential bool              `json:"credential,omitempty"`
	Inputs     resource.Bindings `json:"inputs,omitempty"`
	Name       string            `json:"name" jsonschema:"minLength=1"`
	Deferred   bool              `json:"deferred"`
}
type demoStatus struct {
	Phase string `json:"phase" jsonschema:"enum=Submitted,enum=Applied,enum=DeletionPending,enum=Deleted"`
}

func (Demo) Class() resource.ResourceClass {
	return resource.ResourceClass{
		Dependencies: map[string]resource.DependencyType{
			"account":   {Class: "demo", Version: "v1", Owner: resource.OwnerTypeStudent},
			"member":    {Class: "demo", Version: "v1", Owner: resource.OwnerTypeStudentInTeam},
			"namespace": {Class: "demo", Version: "v1", Owner: resource.OwnerTypeTeam},
		},
		Name:        "demo",
		Version:     "v1",
		Description: "Simulated resource for testing. No external infrastructure.",
		OwnerTypes: []resource.ResourceOwnerType{
			resource.OwnerTypeTeam,
			resource.OwnerTypeStudent,
			resource.OwnerTypeStudentInTeam,
		},
		ProvisionerTypes: []string{resource.NullType, "demo"},
	}
}

func (Demo) Schemas() Schemas {
	return Schemas{
		ResourceSecrets: schemaFor[demoSecrets](),
		SetSpec:         schemaFor[demoSet](),
		ResourceSpec:    schemaFor[demoSpec](),
		ResourceStatus:  schemaFor[demoStatus](),
	}
}

func (Demo) RequiresSecrets(set resource.ResourceSet) bool {
	var seed demoSet
	return json.Unmarshal(set.Spec, &seed) != nil || seed.Credential
}
func (Demo) ValidateSet(context.Context, resource.ResourceSet) error { return nil }
func (Demo) BuildSpec(ctx context.Context, in SpecInput) (json.RawMessage, error) {
	if in.ResourceID <= 0 || in.Team == nil && in.Student == nil {
		return nil, resource.ErrConfiguration
	}
	var seed demoSet
	if err := json.Unmarshal(in.Set.Spec, &seed); err != nil {
		return nil, err
	}
	if seed.Prefix == "" {
		seed.Prefix = "demo"
	}
	owner := ""
	if in.Team != nil {
		owner = fmt.Sprint(in.Team.ID)
	}
	if in.Student != nil {
		owner += fmt.Sprintf("s%d", in.Student.ID)
	}
	inputs := resource.Bindings{}
	for name, dep := range in.Dependencies {
		inputs[name] = dep.ID
	}
	return json.Marshal(demoSpec{
		Credential: seed.Credential,
		Inputs:     inputs,
		Name:       fmt.Sprintf("%s-%d-%s-%d", seed.Prefix, in.Course.ID, owner, in.ResourceID),
		Deferred:   seed.Deferred,
	})
}
func demoStep(ctx context.Context, in OperationInput, pending, done string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var spec demoSpec
	if err := json.Unmarshal(in.Resource.Spec, &spec); err != nil {
		return Result{}, err
	}
	for name, id := range spec.Inputs {
		if in.Dependencies[name].ID != id {
			return Result{}, resource.ErrDependency
		}
	}
	var previous demoStatus
	if len(in.Resource.Status) > 0 {
		if err := json.Unmarshal(in.Resource.Status, &previous); err != nil {
			return Result{}, err
		}
	}
	out := Result{Completed: true}
	if spec.Deferred && previous.Phase != pending && previous.Phase != done {
		done = pending
		out.Completed = false
		out.RequeueAfter = time.Second
	}
	out.Status, _ = json.Marshal(demoStatus{Phase: done})
	return out, nil
}
func (Demo) Apply(ctx context.Context, in OperationInput) (Result, error) {
	out, err := demoStep(ctx, in, "Submitted", "Applied")
	if err != nil || !out.Completed || len(in.Secrets) > 0 {
		return out, err
	}
	var spec demoSpec
	if err = json.Unmarshal(in.Resource.Spec, &spec); err != nil {
		return Result{}, err
	}
	if spec.Credential {
		out.Secrets, err = json.Marshal(demoSecrets{Password: rand.Text()})
	}
	return out, err
}
func (Demo) Delete(ctx context.Context, in OperationInput) (Result, error) {
	return demoStep(ctx, in, "DeletionPending", "Deleted")
}

// DemoFactory has no credentials or connections to initialize.
type DemoFactory struct{}
type demoConfig struct {
	Unhealthy bool `json:"unhealthy,omitempty" jsonschema:"description=Simulate a failed health check"`
}

func (DemoFactory) Type() string            { return "demo" }
func (DemoFactory) Schema() json.RawMessage { return schemaFor[demoConfig]() }
func (DemoFactory) New(record resource.ProvisionerRecord) (Provisioner, error) {
	var config demoConfig
	if err := json.Unmarshal(record.Spec, &config); err != nil {
		return nil, err
	}
	return &demoProvisioner{id: record.ID, name: record.Name, config: config}, nil
}

type demoProvisioner struct {
	config demoConfig
	id     int64
	name   string
}

func (d *demoProvisioner) ID() int64    { return d.id }
func (d *demoProvisioner) Name() string { return d.name }
func (*demoProvisioner) Type() string   { return "demo" }
func (p *demoProvisioner) Health(ctx context.Context) error {
	if p.config.Unhealthy {
		return resource.ErrUnhealthy
	}
	return ctx.Err()
}
