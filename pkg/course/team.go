package course

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/pkg/naming"
)

const (
	Forming   = "forming"
	Pending   = "pending"
	Finalized = "finalized"
	Disbanded = "disbanded"
)

// TeamResource exposes only identifiers and the class name, never driver credentials.
type TeamResource struct {
	SetName       string                     `json:"set_name"`
	PublicNames   map[int64]string           `json:"public_names,omitempty"`
	HasSecrets    map[int64]bool             `json:"has_secrets,omitempty"`
	ExpiresAt     *time.Time                 `json:"expires_at,omitempty"`
	Dependencies  map[string]int64           `json:"dependencies,omitempty"`
	Bindings      map[int64]map[string]int64 `json:"bindings,omitempty"`
	HasDependents map[int64]bool             `json:"has_dependents,omitempty"`
	Blocked       bool                       `json:"blocked,omitempty"`
	Deleting      bool                       `json:"deleting"`
	Limit         int                        `json:"limit"`
	Phases        map[int64]string           `json:"phases,omitempty"`
	SetID         int64                      `json:"set_id"`
	Name          string                     `json:"name"`
	IDs           []int64                    `json:"allocated_ids"`
}

// TeamInvitation describes a pending invitation in one course.
type TeamInvitation struct {
	TeamID    int64  `json:"team_id"`
	TeamName  string `json:"team_name"`
	StudentID int64  `json:"student_id"`
	Username  string `json:"username"`
}

type Team struct {
	MinTeamSize *int           `json:"min_team_size"`
	MaxTeamSize *int           `json:"max_team_size"`
	Resources   []TeamResource `json:"resources,omitempty"`
	Ready       []int64        `json:"ready"`
	FinalizedAt *time.Time     `json:"finalized_at,omitempty"`
	DisbandedAt *time.Time     `json:"disbanded_at,omitempty"`
	ID          int64          `json:"id"`
	CourseID    int64          `json:"course_id"`
	Name        string         `json:"name"`
	Status      string         `json:"status"`
	CreatedAt   time.Time      `json:"created_at"`
	Members     []int64        `json:"members"`
	Invitations []int64        `json:"invitations"`
}

type CreateTeamInput struct {
	CourseID int64  `json:"course_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Status   string `json:"status,omitempty"`
}

type UpdateTeamInput struct {
	Name   *string `json:"name,omitempty"`
	Status *string `json:"status,omitempty"`
}

// TeamChangeRequest accepts a course-scoped username in place of student_id
// for invitations. Only resolved IDs reach the team state machine.
type TeamChangeRequest struct {
	TeamChange
	Username string `json:"username,omitempty"`
}

type TeamChange struct {
	MinTeamSize   SizeChange `json:"min_team_size,omitzero"`
	MaxTeamSize   SizeChange `json:"max_team_size,omitzero"`
	Cascade       bool       `json:"cascade,omitempty"`
	SetID         int64      `json:"set_id,omitempty"`
	ResourceID    int64      `json:"resource_id,omitempty"`
	ReplacementID int64      `json:"replacement_id,omitempty"`
	Action        string     `json:"action"`
	TeamID        int64      `json:"team_id,omitempty"`
	Name          string     `json:"name,omitempty"`
	StudentID     int64      `json:"student_id,omitempty"`
}

var (
	ErrTeamResources   = errors.New("release team resources before disbanding a team or deleting its course")
	ErrTeamState       = errors.New("action unavailable in the current team state")
	ErrFinalizedOnly   = errors.New("only finalized teams can acquire resources")
	ErrTeamRange       = errors.New("team membership must be within the team size range")
	ErrTeamWithdrawal  = errors.New("ask the course manager to change this team membership before withdrawal")
	ErrTeamLocked      = errors.New("student team changes are closed")
	ErrTeamFull        = errors.New("team is full")
	ErrTeamTaken       = errors.New("student already belongs to a team in this course")
	ErrInvalidTeamName = errors.New(
		"team name must be 1–63 lowercase ASCII letters, digits or hyphens, " +
			"starting with a letter and ending with a letter or digit",
	)
	ErrTeamName    = errors.New("team name already exists in this course")
	ErrInvited     = errors.New("student already invited")
	ErrNotEnrolled = errors.New("student must be enrolled in this course")
	ErrTeamMissing = errors.New("team not found")
	ErrTeamInput   = errors.New("invalid team action or arguments")
)

func (t Team) IsReady(id int64) bool { return slices.Contains(t.Ready, id) }
func (t Team) InRange(c Course) bool {
	return len(t.Members) >= t.Minimum(c) && len(t.Members) <= t.Maximum(c)
}

func (t Team) CanWithdraw(c Course, self bool) error {
	if t.Status == Finalized && (self || len(t.Members) <= t.Minimum(c)) {
		return ErrTeamWithdrawal
	}
	if self && (t.Status == Pending || c.TeamPolicy == InstructorPolicy) {
		return ErrTeamWithdrawal
	}
	return nil
}

func (t *Team) ResetConsent() {
	t.Ready = nil
	if t.Status == Pending {
		t.Status = Forming
	}
}

func removeID(ids []int64, id int64) []int64 {
	return slices.DeleteFunc(ids, func(n int64) bool { return n == id })
}

// Transition is evaluated under the course lock in both stores. The actor is
// the authenticated student ID, or zero for an authorized course manager.
func (m TeamChange) Transition(c Course, teams []Team, actor int64, enrolled map[int64]bool, now time.Time) (Team, error) {
	var t Team
	if m.Action == "update" && actor != 0 {
		return t, ErrForbidden
	}
	if (m.MinTeamSize.Set || m.MaxTeamSize.Set) != (m.Action == "update") {
		return t, ErrTeamInput
	}
	if actor != 0 {
		if !enrolled[actor] || c.TeamPolicy == InstructorPolicy {
			return t, ErrForbidden
		}
		if !c.TeamsOpen(now) {
			return t, ErrTeamLocked
		}
	}
	for _, other := range teams {
		if other.ID == m.TeamID {
			t = other
			t.Members = slices.Clone(t.Members)
			t.Invitations = slices.Clone(t.Invitations)
			t.Ready = slices.Clone(t.Ready)
		}
	}
	if m.Action != "create" && t.ID == 0 {
		return t, ErrTeamMissing
	}
	if t.Status == Disbanded || actor != 0 && t.ID != 0 && t.Status != Forming {
		return t, ErrTeamState
	}
	if m.Action == "create" || m.Action == "rename" {
		if m.Action == "rename" && actor != 0 {
			return t, ErrForbidden
		}
		if !naming.ValidLabel(m.Name) {
			return t, ErrInvalidTeamName
		}
		if m.Action == "create" && m.TeamID != 0 {
			return t, ErrTeamInput
		}
		for _, other := range teams {
			if other.Status != Disbanded && other.ID != t.ID && strings.EqualFold(other.Name, m.Name) {
				return t, ErrTeamName
			}
		}
	}
	var join, leave int64
	switch m.Action {
	case "create":
		t = Team{CourseID: c.ID, Name: m.Name, Status: Forming, CreatedAt: now}
		join = actor
	case "update":
		return t.updateSize(c, m)
	case "rename":
		t.Name = m.Name
	case "disband":
		if actor != 0 {
			return t, ErrForbidden
		}
		t.Status = Disbanded
		t.DisbandedAt = &now
	case "add", "remove", "replace":
		if actor != 0 {
			return t, ErrForbidden
		}
		if m.StudentID <= 0 {
			return t, ErrTeamInput
		}
		if m.Action == "add" {
			join = m.StudentID
		} else {
			leave = m.StudentID
			if !slices.Contains(t.Members, leave) {
				return t, ErrTeamInput
			}
			if m.Action == "replace" {
				if m.ReplacementID <= 0 {
					return t, ErrTeamInput
				}
				join = m.ReplacementID
			}
		}
	case "invite":
		if actor == 0 || !slices.Contains(t.Members, actor) {
			return t, ErrForbidden
		}
		if m.StudentID <= 0 {
			return t, ErrTeamInput
		}
		if slices.Contains(t.Invitations, m.StudentID) {
			return t, ErrInvited
		}
		join = m.StudentID
	case "cancel":
		if actor != 0 && !slices.Contains(t.Members, actor) {
			return t, ErrForbidden
		}
		if !slices.Contains(t.Invitations, m.StudentID) {
			return t, ErrTeamInput
		}
		t.Invitations = removeID(t.Invitations, m.StudentID)
	case "accept", "decline":
		if actor == 0 || !slices.Contains(t.Invitations, actor) {
			return t, ErrForbidden
		}
		t.Invitations = removeID(t.Invitations, actor)
		if m.Action == "accept" {
			join = actor
		}
	case "leave":
		if actor == 0 || !slices.Contains(t.Members, actor) {
			return t, ErrForbidden
		}
		leave = actor
	case "ready", "unready":
		if actor == 0 || !slices.Contains(t.Members, actor) {
			return t, ErrForbidden
		}
		if m.Action == "unready" {
			t.Ready = removeID(t.Ready, actor)
			break
		}
		if !t.InRange(c) {
			return t, ErrTeamRange
		}
		if !t.IsReady(actor) {
			t.Ready = append(t.Ready, actor)
		}
		if len(t.Ready) == len(t.Members) {
			if c.TeamPolicy == ApprovalPolicy {
				t.Status = Pending
			} else {
				t.Status = Finalized
				t.FinalizedAt = &now
			}
		}
	case "approve", "reject", "finalize":
		if actor != 0 {
			return t, ErrForbidden
		}
		if m.Action == "finalize" {
			if t.Status != Forming {
				return t, ErrTeamState
			}
		} else if t.Status != Pending {
			return t, ErrTeamState
		}
		if m.Action == "reject" {
			t.ResetConsent()
			break
		}
		if !t.InRange(c) {
			return t, ErrTeamRange
		}
		t.Status = Finalized
		t.FinalizedAt = &now
	default:
		return t, ErrTeamInput
	}
	if leave != 0 {
		t.Members = removeID(t.Members, leave)
	}
	if join != 0 {
		if !enrolled[join] {
			return t, ErrNotEnrolled
		}
		for _, other := range teams {
			if other.Status != Disbanded && slices.Contains(other.Members, join) {
				return t, ErrTeamTaken
			}
		}
		if len(t.Members) >= t.Maximum(c) {
			return t, ErrTeamFull
		}
		if m.Action == "invite" {
			t.Invitations = append(t.Invitations, join)
		} else {
			t.Invitations = removeID(t.Invitations, join)
			t.Members = append(t.Members, join)
		}
	}
	if leave != 0 || join != 0 && m.Action != "invite" {
		t.ResetConsent()
		if t.Status == Finalized && !t.InRange(c) {
			return t, ErrTeamRange
		}
	}
	if t.Status != Forming || len(t.Members) == 0 {
		t.Invitations = nil
	}
	slices.Sort(t.Ready)
	slices.Sort(t.Members)
	slices.Sort(t.Invitations)
	return t, nil
}

func (s TeamResource) Expired() bool {
	return s.ExpiresAt != nil && !time.Now().Before(*s.ExpiresAt)
}
