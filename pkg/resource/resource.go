package resource

import (
	"encoding/json"
	"time"
)

// ProvisionerRecord is the durable part of an infrastructure target. Never return
// its configuration in class discovery, resource status or course responses.
type ProvisionerRecord struct {
	ID   int64
	Name string
	Type string
	Spec json.RawMessage `json:"-"`
}

type DesiredState string
type Phase string

const (
	Present  DesiredState = "present"
	Absent   DesiredState = "absent"
	Pending  Phase        = "pending"
	Applying Phase        = "applying"
	Active   Phase        = "active"
	Deleting Phase        = "deleting"
	Failed   Phase        = "failed"
)

type ResourceClass struct {
	Dependencies     map[string]DependencyType `json:"dependencies,omitempty"`
	ProvisionerTypes []string                  `json:"provisioner_types,omitempty"`
	OwnerTypes       []ResourceOwnerType       `json:"owner_types,omitempty"`
	ID               int64                     `json:"id"`
	Name             string                    `json:"name"`
	Version          string                    `json:"version"`
	Description      string                    `json:"description"`
}

type CreateResourceClassInput struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
}

type UpdateResourceClassInput struct {
	Description *string `json:"description"`
}

type ResourceOwnerType string

const (
	OwnerTypeCourse        ResourceOwnerType = "Course"
	OwnerTypeStudent       ResourceOwnerType = "Student"
	OwnerTypeTeam          ResourceOwnerType = "Team"
	OwnerTypeStudentInTeam ResourceOwnerType = "StudentInTeam"
)

// StudentInfo is the student identity available during spec generation.
type StudentInfo struct {
	ID       int64
	Username string
}

// TeamInfo captures membership at acquisition, ordered by student ID.
// Subsequent membership changes do not mutate a generated specification.
type TeamInfo struct {
	ID      int64
	Name    string
	Members []StudentInfo
}

type ResourceSet struct {
	Name         string     `json:"name,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	Dependencies Bindings   `json:"dependencies,omitempty"`
	Deleting     bool       `json:"deleting"`
	// AllocationCount is populated by the course list for manager confirmation.
	AllocationCount int               `json:"-"`
	ID              int64             `json:"id"`
	CourseID        int64             `json:"course_id"`
	ResourceClassID int64             `json:"resource_class_id"`
	OwnerType       ResourceOwnerType `json:"owner_type"`
	Spec            json.RawMessage   `json:"spec"`
	ProvisionerID   int64             `json:"provisioner_id"`

	// some extra metadata
	CreatedAt   time.Time `json:"created_at"`
	LastUpdated time.Time `json:"last_updated"`
}

// Resource is a persistent grant. Phase belongs to MCM. Status belongs to
// the driver. A nil NextAttempt means no scheduled work.
type Resource struct {
	SecretsCiphertext string          `json:"-"`
	TeamID            int64           `json:"team_id,omitempty"`
	HasDependents     bool            `json:"-"`
	Dependencies      Bindings        `json:"dependencies,omitempty"`
	DesiredState      DesiredState    `json:"desired_state"`
	Phase             Phase           `json:"phase"`
	Generation        int64           `json:"generation"`
	NextAttempt       *time.Time      `json:"-"`
	ID                int64           `json:"id"`
	ResourceSetID     int64           `json:"resource_set_id"`
	ResourceClassID   int64           `json:"resource_class_id"`
	OwnerID           int64           `json:"owner_id"`
	Spec              json.RawMessage `json:"spec"`
	Status            json.RawMessage `json:"status"`

	// some extra metadata
	CreatedAt   time.Time `json:"created_at"`
	LastUpdated time.Time `json:"last_updated"`
}

type Schemas struct {
	SetSpec         json.RawMessage `json:"set_spec"`
	ResourceSpec    json.RawMessage `json:"resource_spec"`
	ResourceStatus  json.RawMessage `json:"resource_status"`
	ResourceSecrets json.RawMessage `json:"resource_secrets,omitempty"`
}

// PublicName is the one explicitly public display field in driver status.
// Never project the whole status or spec into the grant inventory.
func (r Resource) PublicName() string {
	var status struct {
		Name string `json:"public_name"`
	}
	if json.Unmarshal(r.Status, &status) != nil {
		return ""
	}
	return status.Name
}
