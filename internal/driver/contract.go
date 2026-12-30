package driver

import (
	"context"
	"encoding/json"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

// Driver is stateless. All methods may run concurrently, even on the same
// receiver. ValidateSet and BuildSpec must be deterministic and side-effect
// free. Apply and Delete must be idempotent for a stable resource ID.
// Delete succeeds when the external object is already absent.
type Driver interface {
	Class() resource.ResourceClass
	Schemas() Schemas
	ValidateSet(context.Context, resource.ResourceSet) error
	BuildSpec(context.Context, SpecInput) (json.RawMessage, error)
	Apply(context.Context, OperationInput) (Result, error)
	Delete(context.Context, OperationInput) (Result, error)
}

// RequiresSecrets defaults to true for drivers with a secrets schema.
// A class with optional credentials can opt out for individual sets.
func RequiresSecrets(d Driver, set resource.ResourceSet) bool {
	if optional, ok := d.(interface {
		RequiresSecrets(resource.ResourceSet) bool
	}); ok {
		return optional.RequiresSecrets(set)
	}
	return len(d.Schemas().ResourceSecrets) > 0
}

// SpecInput is a snapshot used once, before committing an allocation.
// Only the applicable owner fields are populated.
type SpecInput struct {
	// ClaimID is a fresh UUID for external ownership, persisted by drivers that need it.
	ClaimID string
	// TakenNames contains persisted spec.name values for this class, including pending releases.
	TakenNames map[string]bool
	// Dependencies contains named grant snapshots, including spec and driver status.
	Dependencies map[string]resource.Resource
	Set          resource.ResourceSet
	Course       CourseInfo
	Student      *StudentInfo
	Team         *TeamInfo
	ResourceID   int64
}
type CourseInfo struct {
	ID         int64
	Code, Term string
}
type StudentInfo = resource.StudentInfo
type TeamInfo = resource.TeamInfo

// OperationInput is borrowed for one invocation. Never retain the provisioner
// or use it from another goroutine. Spec is immutable across retries and delete.
type OperationInput struct {
	// Secrets contains only this grant's previously saved private output.
	Secrets json.RawMessage `json:"-"`
	// Dependencies contains named grant snapshots, including spec and driver status.
	Dependencies map[string]resource.Resource
	Resource     resource.Resource
	Provisioner  Provisioner
}

// Completed ends the operation. A completed Apply may request a future check.
// An incomplete result needs a positive delay. An error takes precedence over
// the result and leaves the previous status intact for retry.
type Result struct {
	// Secrets replaces the private output. Nil preserves it across retries.
	Secrets      json.RawMessage `json:"-"`
	Status       json.RawMessage
	Completed    bool
	RequeueAfter time.Duration
}

type Schemas = resource.Schemas
