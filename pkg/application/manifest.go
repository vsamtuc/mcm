package application

import (
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

const ManifestVersion = "mcm/v1alpha1"

type CourseManifest struct {
	APIVersion string     `json:"apiVersion" jsonschema:"enum=mcm/v1alpha1"`
	Kind       string     `json:"kind" jsonschema:"enum=Course"`
	Spec       CourseSpec `json:"spec"`
}

type ProvisionerManifest struct {
	APIVersion string          `json:"apiVersion" jsonschema:"enum=mcm/v1alpha1"`
	Kind       string          `json:"kind" jsonschema:"enum=Provisioner"`
	Spec       ProvisionerSpec `json:"spec"`
}

type CourseSpec struct {
	EnrollmentPassword string             `json:"enrollment_password,omitempty"`
	Code               string             `json:"code"`
	Title              string             `json:"title"`
	Term               string             `json:"term"`
	Active             *bool              `json:"active,omitempty"`
	Deadline           time.Time          `json:"add_drop_deadline"`
	TeamPolicy         string             `json:"team_formation_policy,omitempty" jsonschema:"enum=student,enum=approval,enum=instructor"`
	MinTeamSize        *int               `json:"min_team_size,omitempty" jsonschema:"minimum=1"`
	MaxTeamSize        *int               `json:"max_team_size,omitempty" jsonschema:"minimum=1"`
	TeamLockDate       *time.Time         `json:"team_lock_date,omitempty"`
	Instructors        map[string]string  `json:"instructors,omitempty"`
	Defaults           map[string]string  `json:"default_provisioners,omitempty"`
	Sets               map[string]SetSpec `json:"resource_sets,omitempty"`
}

type SetSpec struct {
	Class        string                     `json:"class"`
	Version      string                     `json:"version"`
	Owner        resource.ResourceOwnerType `json:"owner_type" jsonschema:"enum=Team,enum=Student,enum=StudentInTeam"`
	Provisioner  string                     `json:"provisioner,omitempty"`
	ExpiresAt    *time.Time                 `json:"expires_at,omitempty"`
	Dependencies map[string]string          `json:"dependencies,omitempty"`
	Spec         map[string]any             `json:"spec,omitempty"`
}

type ProvisionerSpec struct {
	Name   string         `json:"name"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
}
