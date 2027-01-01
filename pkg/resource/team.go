package resource

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrCourseInactive     = errors.New("cannot acquire resources while the course is inactive")
	ErrSecretsUnavailable = errors.New("encrypted secret storage unavailable")
	ErrExpired            = errors.New("resource set grant period has ended")
	ErrSetDeleting        = errors.New("resource set is being removed")
	ErrSetChanged         = errors.New("the number of resources changed. Review the set and confirm removal again")
	ErrLimit              = errors.New("owner has reached the resource limit for this set")
	ErrUnavailable        = errors.New("resource driver unavailable")
	ErrConfiguration      = errors.New("invalid resource set configuration")
	ErrProvision          = errors.New("provisioning incomplete, ask a course manager to release the allocation before trying again")
	ErrRelease            = errors.New("cleanup incomplete, retry release")
)

// OwnerLimit reads the shared owner policy under the course lock. Existing
// sets without a limit default to one allocation per team.
func (s ResourceSet) OwnerLimit() (int, error) {
	var fields map[string]json.RawMessage
	if len(s.Spec) > 0 && (json.Unmarshal(s.Spec, &fields) != nil || fields == nil) {
		return 0, ErrConfiguration
	}
	limit := 1
	if raw, ok := fields["limit"]; ok {
		if string(raw) == "null" || json.Unmarshal(raw, &limit) != nil || limit < 1 {
			return 0, ErrConfiguration
		}
	}
	return limit, nil
}

// TeamSet is the public projection of a set. Provider configuration stays private.
type TeamSet struct {
	SetName         string            `json:"set_name,omitempty"`
	CourseInactive  bool              `json:"course_inactive,omitempty"`
	ExpiresAt       *time.Time        `json:"expires_at,omitempty"`
	Plan            *RemovalPlan      `json:"removal,omitempty"`
	OwnerType       ResourceOwnerType `json:"owner_type"`
	Dependencies    Bindings          `json:"dependencies,omitempty"`
	ProvisionerID   int64             `json:"provisioner_id"`
	Deleting        bool              `json:"deleting"`
	AllocationCount *int              `json:"allocation_count,omitempty"`
	ID              int64             `json:"id"`
	ClassID         int64             `json:"class_id"`
	Name            string            `json:"name"`
	Version         string            `json:"version"`
	Limit           int               `json:"limit"`
}

// Grant is the public allocation view. Driver spec and status stay private.
type Grant struct {
	PublicName    string            `json:"public_name,omitempty"`
	HasSecrets    bool              `json:"has_secrets,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	Releasing     bool              `json:"releasing,omitempty"`
	ID            int64             `json:"id"`
	SetID         int64             `json:"set_id"`
	OwnerType     ResourceOwnerType `json:"owner_type"`
	OwnerID       int64             `json:"owner_id"`
	TeamID        int64             `json:"team_id,omitempty"`
	Phase         Phase             `json:"phase"`
	Dependencies  Bindings          `json:"dependencies,omitempty"`
	HasDependents bool              `json:"has_dependents,omitempty"`
}

type Removal struct {
	Cascade      bool
	Expected     *int
	ExpectedSets string
}

func (s ResourceSet) ExpiredAt(now time.Time) bool {
	return s.ExpiresAt != nil && !now.Before(*s.ExpiresAt)
}

// BoundBy keeps grant lifetimes nested along every edge of the immutable DAG.
func (s *ResourceSet) BoundBy(target ResourceSet) {
	if target.ExpiresAt != nil && (s.ExpiresAt == nil || target.ExpiresAt.Before(*s.ExpiresAt)) {
		s.ExpiresAt = target.ExpiresAt
	}
}

func (s TeamSet) Expired() bool {
	return s.ExpiresAt != nil && !time.Now().Before(*s.ExpiresAt)
}
