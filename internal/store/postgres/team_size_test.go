package postgres

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/store/memory"
	testpg "github.com/vsamtuc/mcm/internal/testsupport/postgres"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/store"
)

func TestTeamSizeOverrides(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseTeamSizes(t, memory.New()) })
	t.Run("postgres", func(t *testing.T) {
		if testing.Short() {
			t.Skip("requires PostgreSQL")
		}
		db := openDB(t, testpg.Start(t.Context(), t).ConnURI())
		applyMigrations(t, db)
		exerciseTeamSizes(t, New(db))
		down, err := os.ReadFile("../../../db/migrations/0015_team_size_overrides.down.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(down)); err == nil || !strings.Contains(err.Error(), "Clear team size overrides") {
			t.Fatalf("expected downgrade to reject current overrides, got %v", err)
		}
		if _, err = db.Exec("UPDATE teams SET max_team_size=NULL WHERE status='finalized'"); err != nil {
			t.Fatal(err)
		}
		applyFiles(t, db, "0015_team_size_overrides.down.sql", "0015_team_size_overrides.up.sql")
		teams, err := New(db).ListTeams(t.Context(), 1)
		if err != nil || len(teams) != 2 {
			t.Fatal("migrated teams", teams, err)
		}
		for _, team := range teams {
			if team.MinTeamSize != nil || team.MaxTeamSize != nil {
				t.Fatalf("expected inheritance after migration: %+v", team)
			}
		}
	})
}

func exerciseTeamSizes(t *testing.T, s store.Store) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	one, two, three := 1, 2, 3
	c, err := s.CreateCourse(ctx, course.CreateCourseInput{
		Code: "LAB", Title: "Lab", Term: "Spring", AddDropDeadline: time.Now().Add(time.Hour),
		MinTeamSize: &two, MaxTeamSize: &three, TeamPolicy: course.ApprovalPolicy,
	})
	check(err)
	for i := 1; i <= 5; i++ {
		sub := uuid.NewString()
		check(s.EnsureStudent(ctx, sub, fmt.Sprintf("student%d", i)))
		id, err := s.FindStudentIDBySubject(ctx, sub)
		check(err)
		check(s.EnrollStudent(ctx, c.ID, id))
	}
	change := func(actor int64, m course.TeamChange, want error) course.Team {
		t.Helper()
		team, err := s.ApplyTeamChange(ctx, c.ID, actor, m)
		if !errors.Is(err, want) {
			t.Fatalf("%+v: got %v, want %v", m, err, want)
		}
		return team
	}
	pending := func(name string, first int64) int64 {
		id := change(first, course.TeamChange{Action: "create", Name: name}, nil).ID
		change(0, course.TeamChange{Action: "add", TeamID: id, StudentID: first + 1}, nil)
		for _, sid := range []int64{first, first + 1} {
			change(sid, course.TeamChange{Action: "ready", TeamID: id}, nil)
		}
		return id
	}
	a, b := pending("alpha", 1), pending("beta", 3)
	set := func(value *int) course.SizeChange { return course.SizeChange{Set: true, Value: value} }
	// Pinning the current minimum should preserve pending approval.
	update := course.TeamChange{Action: "update", TeamID: b, MinTeamSize: set(&two), MaxTeamSize: set(&two)}
	change(3, update, course.ErrForbidden)
	change(0, update, nil)
	_, err = s.UpdateCourse(ctx, c.ID, course.UpdateCourseInput{MinTeamSize: &one})
	check(err)
	teams, err := s.ListTeams(ctx, c.ID)
	check(err)
	if teams[0].Status != course.Forming || len(teams[0].Ready) != 0 ||
		teams[1].Status != course.Pending || len(teams[1].Ready) != 2 {
		t.Fatalf("incorrect readiness after course change: %+v", teams)
	}
	change(0, course.TeamChange{Action: "update", TeamID: b, MaxTeamSize: set(nil), MinTeamSize: set(&three)}, course.ErrTeamSize)
	change(0, course.TeamChange{Action: "approve", TeamID: b}, nil)
	change(0, course.TeamChange{Action: "add", TeamID: b, StudentID: 5}, course.ErrTeamFull)
	checkWithdrawal := s.UnenrollStudent(ctx, c.ID, 3)
	if !errors.Is(checkWithdrawal, course.ErrTeamWithdrawal) {
		t.Fatalf("withdrawal: %v", checkWithdrawal)
	}
	change(0, course.TeamChange{Action: "update", TeamID: b, MinTeamSize: set(nil)}, nil)
	current, err := s.GetTeam(ctx, b)
	check(err)
	if current.MinTeamSize != nil || current.MaxTeamSize == nil || *current.MaxTeamSize != 2 || current.Status != course.Finalized {
		t.Fatalf("partial clear: %+v", current)
	}
	check(s.UnenrollStudent(ctx, c.ID, 3))
	_, err = s.UpdateCourse(ctx, c.ID, course.UpdateCourseInput{MinTeamSize: &two})
	if !errors.Is(err, course.ErrTeamSize) {
		t.Fatalf("invalid finalized team accepted: %v", err)
	}
	change(0, course.TeamChange{Action: "update", TeamID: b, MinTeamSize: set(&two)}, course.ErrTeamSize)
	change(0, course.TeamChange{Action: "update", TeamID: a, MinTeamSize: set(&three)}, nil)
	change(1, course.TeamChange{Action: "ready", TeamID: a}, course.ErrTeamRange)
	_, err = s.UpdateCourse(ctx, c.ID, course.UpdateCourseInput{MaxTeamSize: &two})
	if !errors.Is(err, course.ErrTeamSize) {
		t.Fatalf("effective minimum exceeds maximum: %v", err)
	}
	change(0, course.TeamChange{Action: "disband", TeamID: a}, nil)
	_, err = s.UpdateCourse(ctx, c.ID, course.UpdateCourseInput{MaxTeamSize: &two})
	check(err)
	change(0, course.TeamChange{Action: "update", TeamID: a, MinTeamSize: set(nil)}, course.ErrTeamState)
}
