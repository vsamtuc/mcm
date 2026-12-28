package application

import "github.com/vsamtuc/mcm/pkg/course"

// Dashboard lists managed courses for staff and enrollments for students.
type Dashboard struct {
	Username   string          `json:"username"`
	Roles      []string        `json:"roles"`
	AcademicID int64           `json:"academic_id,omitempty"`
	Courses    []course.Course `json:"courses"`
}
