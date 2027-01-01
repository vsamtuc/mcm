package course

import (
	"errors"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/pkg/naming"
)

// Course represents a course offering students can enroll in.
type Course struct {
	PasswordRequired bool         `json:"password_required"`
	MinTeamSize      int          `json:"min_team_size,omitempty"`
	TeamPolicy       string       `json:"team_formation_policy,omitempty"`
	MaxTeamSize      int          `json:"max_team_size,omitempty"`
	TeamLockDate     *time.Time   `json:"team_lock_date,omitempty"`
	AddDropDeadline  time.Time    `json:"add_drop_deadline"`
	ID               int64        `json:"id"`
	Code             string       `json:"code"`
	Title            string       `json:"title"`
	Term             string       `json:"term"`
	Active           bool         `json:"active"`
	Instructors      []Instructor `json:"instructors"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
}

// Instructor links a professor to a course and captures their role.
type Instructor struct {
	ProfessorID int64  `json:"professor_id"`
	Role        string `json:"role"`
}

// CreateCourseInput captures the fields required to create a course.
type CreateCourseInput struct {
	EnrollmentPassword string       `json:"enrollment_password,omitempty"`
	MinTeamSize        *int         `json:"min_team_size,omitempty"`
	TeamPolicy         string       `json:"team_formation_policy,omitempty"`
	MaxTeamSize        *int         `json:"max_team_size,omitempty"`
	TeamLockDate       *time.Time   `json:"team_lock_date,omitempty"`
	AddDropDeadline    time.Time    `json:"add_drop_deadline"`
	Code               string       `json:"code"`
	Title              string       `json:"title"`
	Term               string       `json:"term"`
	Instructors        []Instructor `json:"instructors"`
}

// UpdateCourseInput contains fields that can be patched on a course.
type UpdateCourseInput struct {
	MinTeamSize     *int          `json:"min_team_size,omitempty"`
	TeamPolicy      string        `json:"team_formation_policy,omitempty"`
	ClearTeamLock   bool          `json:"clear_team_lock,omitempty"`
	MaxTeamSize     *int          `json:"max_team_size,omitempty"`
	TeamLockDate    *time.Time    `json:"team_lock_date,omitempty"`
	Active          *bool         `json:"active"`
	AddDropDeadline *time.Time    `json:"add_drop_deadline"`
	Code            *string       `json:"code"`
	Title           *string       `json:"title"`
	Term            *string       `json:"term"`
	Instructors     *[]Instructor `json:"instructors"`
}

func (c Course) TeamsOpen(now time.Time) bool {
	return c.TeamPolicy != InstructorPolicy && c.Active && (c.TeamLockDate == nil || now.Before(*c.TeamLockDate))
}

const (
	DefaultTeamSize  = 4
	StudentPolicy    = "student"
	ApprovalPolicy   = "approval"
	InstructorPolicy = "instructor"
)

func (i CreateCourseInput) Minimum() int {
	if i.MinTeamSize == nil {
		return 1
	}
	return *i.MinTeamSize
}
func (i CreateCourseInput) Policy() string {
	if i.TeamPolicy == "" {
		return StudentPolicy
	}
	return i.TeamPolicy
}

func validPolicy(p string) bool {
	return p == StudentPolicy || p == ApprovalPolicy || p == InstructorPolicy
}

var ErrPolicy = errors.New("team formation policy must be student, approval or instructor")

// Check the resulting range against current teams before changing course settings.
func (c Course) WithTeamSettings(i UpdateCourseInput, teams []Team) (Course, error) {
	if i.MinTeamSize != nil {
		c.MinTeamSize = *i.MinTeamSize
	}
	if i.MaxTeamSize != nil {
		c.MaxTeamSize = *i.MaxTeamSize
	}
	if i.TeamPolicy != "" {
		c.TeamPolicy = i.TeamPolicy
	}
	if c.MinTeamSize > c.MaxTeamSize {
		return c, ErrTeamSize
	}
	for _, t := range teams {
		if t.Status == Disbanded {
			continue
		}
		if len(t.Members) > c.MaxTeamSize || (t.Status != Forming && len(t.Members) < c.MinTeamSize) {
			return c, ErrTeamSize
		}
	}
	return c, nil
}

func (input CreateCourseInput) TeamSize() int {
	if input.MaxTeamSize == nil {
		return DefaultTeamSize
	}
	return *input.MaxTeamSize
}

var ErrTeamSize = errors.New("team sizes must satisfy 1 ≤ minimum ≤ maximum and accommodate existing teams")
var ErrTeamLockDate = errors.New("team lock cannot precede the add/drop deadline")

func (c Course) EnrollmentOpen(now time.Time) bool {
	return c.Active && now.Before(c.AddDropDeadline)
}

var (
	ErrDeadlineRequired = errors.New("add/drop deadline is required")
	ErrEnrollmentClosed = errors.New("enrollment and withdrawal are closed")
	ErrDuplicateCode    = errors.New("course code already exists")
	errInvalidCode      = errors.New(
		"course code must be 1–16 ASCII letters, digits or hyphens, " +
			"starting with a letter and ending with a letter or digit",
	)
	errEmptyTitle = errors.New("course title cannot be empty")
	errEmptyTerm  = errors.New("course term cannot be empty")
	// ErrNotFound indicates the requested course does not exist.
	ErrNotFound = errors.New("course not found")
	// ErrUnauthenticated indicates no user was provided in context.
	ErrUnauthenticated = errors.New("authentication required")
	// ErrForbidden indicates the user lacks required permissions.
	ErrForbidden = errors.New("insufficient permissions")
)

// ValidateCreate ensures the input has minimally acceptable data.
func ValidateCreate(input CreateCourseInput) error {
	if err := ValidateEnrollmentPassword(input.EnrollmentPassword); err != nil {
		return err
	}
	if !validPolicy(input.Policy()) {
		return ErrPolicy
	}
	if input.Minimum() < 1 || input.TeamSize() < input.Minimum() {
		return ErrTeamSize
	}
	if input.TeamLockDate != nil && input.TeamLockDate.Before(input.AddDropDeadline) {
		return ErrTeamLockDate
	}
	if input.AddDropDeadline.IsZero() {
		return ErrDeadlineRequired
	}
	if !naming.ValidCourseCode(input.Code) {
		return errInvalidCode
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
	if input.TeamPolicy != "" && !validPolicy(input.TeamPolicy) {
		return ErrPolicy
	}
	if input.MinTeamSize != nil && *input.MinTeamSize < 1 || input.MaxTeamSize != nil && *input.MaxTeamSize < 1 {
		return ErrTeamSize
	}
	if input.ClearTeamLock && input.TeamLockDate != nil {
		return errors.New("cannot set and clear the team lock together")
	}
	if input.MinTeamSize == nil && input.TeamPolicy == "" && input.TeamLockDate == nil && !input.ClearTeamLock && input.MaxTeamSize == nil && input.Active == nil && input.AddDropDeadline == nil && input.Code == nil && input.Title == nil && input.Term == nil && input.Instructors == nil {
		return errors.New("no fields provided for update")
	}
	if input.Code != nil && !naming.ValidCourseCode(*input.Code) {
		return errInvalidCode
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
