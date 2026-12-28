package course

import (
	"errors"
	"strings"
	"time"
)

// Course represents a course offering students can enroll in.
type Course struct {
	AddDropDeadline time.Time    `json:"add_drop_deadline"`
	ID              int64        `json:"id"`
	Code            string       `json:"code"`
	Title           string       `json:"title"`
	Term            string       `json:"term"`
	Active          bool         `json:"active"`
	Instructors     []Instructor `json:"instructors"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

// Instructor links a professor to a course and captures their role.
type Instructor struct {
	ProfessorID int64  `json:"professor_id"`
	Role        string `json:"role"`
}

// CreateCourseInput captures the fields required to create a course.
type CreateCourseInput struct {
	AddDropDeadline time.Time    `json:"add_drop_deadline"`
	Code            string       `json:"code"`
	Title           string       `json:"title"`
	Term            string       `json:"term"`
	Instructors     []Instructor `json:"instructors"`
}

// UpdateCourseInput contains fields that can be patched on a course.
type UpdateCourseInput struct {
	Active          *bool         `json:"active"`
	AddDropDeadline *time.Time    `json:"add_drop_deadline"`
	Code            *string       `json:"code"`
	Title           *string       `json:"title"`
	Term            *string       `json:"term"`
	Instructors     *[]Instructor `json:"instructors"`
}

func (c Course) EnrollmentOpen(now time.Time) bool {
	return c.Active && now.Before(c.AddDropDeadline)
}

var (
	ErrDeadlineRequired = errors.New("add/drop deadline is required")
	ErrEnrollmentClosed = errors.New("enrollment and withdrawal are closed")
	ErrDuplicateCode    = errors.New("course code already exists")
	errEmptyCode        = errors.New("course code cannot be empty")
	errEmptyTitle       = errors.New("course title cannot be empty")
	errEmptyTerm        = errors.New("course term cannot be empty")
	// ErrNotFound indicates the requested course does not exist.
	ErrNotFound = errors.New("course not found")
	// ErrUnauthenticated indicates no user was provided in context.
	ErrUnauthenticated = errors.New("authentication required")
	// ErrForbidden indicates the user lacks required permissions.
	ErrForbidden = errors.New("insufficient permissions")
)

// ValidateCreate ensures the input has minimally acceptable data.
func ValidateCreate(input CreateCourseInput) error {
	if input.AddDropDeadline.IsZero() {
		return ErrDeadlineRequired
	}
	if strings.TrimSpace(input.Code) == "" {
		return errEmptyCode
	}
	if strings.TrimSpace(input.Title) == "" {
		return errEmptyTitle
	}
	if strings.TrimSpace(input.Term) == "" {
		return errEmptyTerm
	}
	return nil
}

// ValidateUpdate ensures update payloads contain at least one field.
func ValidateUpdate(input UpdateCourseInput) error {
	if input.AddDropDeadline != nil && input.AddDropDeadline.IsZero() {
		return ErrDeadlineRequired
	}
	if input.Active == nil && input.AddDropDeadline == nil && input.Code == nil && input.Title == nil && input.Term == nil && input.Instructors == nil {
		return errors.New("no fields provided for update")
	}
	if input.Code != nil && strings.TrimSpace(*input.Code) == "" {
		return errEmptyCode
	}
	if input.Title != nil && strings.TrimSpace(*input.Title) == "" {
		return errEmptyTitle
	}
	if input.Term != nil && strings.TrimSpace(*input.Term) == "" {
		return errEmptyTerm
	}
	return nil
}

// RosterEntry excludes identity-provider details from course rosters.
type RosterEntry struct {
	StudentID    int64  `json:"student_id"`
	Username     string `json:"username"`
	UniversityID string `json:"university_id,omitempty"`
}
