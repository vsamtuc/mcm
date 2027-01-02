package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	testpg "github.com/vsamtuc/mcm/internal/testsupport/postgres"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/store"
)

func TestCompetingInvitations(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseInvitations(t, memory.New(), nil) })
	t.Run("postgres", func(t *testing.T) {
		if testing.Short() {
			t.Skip("requires PostgreSQL")
		}
		db := openDB(t, testpg.Start(t.Context(), t).ConnURI())
		applyMigrations(t, db)
		exerciseInvitations(t, New(db), db)
	})
}

func exerciseInvitations(t *testing.T, s store.Store, db *sql.DB) {
	ctx := t.Context()
	svc := service.New(s)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	students := map[int64]context.Context{}
	for i := 1; i <= 4; i++ {
		u := auth.User{Subject: uuid.NewString(), Username: fmt.Sprintf("student%d", i), Roles: []string{"student"}}
		check(s.EnsureStudent(ctx, u.Subject, u.Username))
		id, err := s.FindStudentIDBySubject(ctx, u.Subject)
		check(err)
		students[id] = auth.WithUser(ctx, u)
	}
	create := func(code string) int64 {
		size := 2
		c, err := s.CreateCourse(ctx, course.CreateCourseInput{
			Code: code, Title: "Lab", Term: "Spring", MaxTeamSize: &size, AddDropDeadline: time.Now().Add(time.Hour),
		})
		check(err)
		for id := range students {
			check(s.EnrollStudent(ctx, c.ID, id))
		}
		return c.ID
	}
	cid, other := create("LAB1"), create("LAB2")
	team := func(cid, actor int64, name string) course.Team {
		team, err := s.ApplyTeamChange(ctx, cid, actor, course.TeamChange{Action: "create", Name: name})
		check(err)
		return team
	}
	a, b, c := team(cid, 1, "alpha"), team(cid, 2, "beta"), team(other, 1, "gamma")
	change := func(team course.Team, actor int64, action string, target int64) {
		t.Helper()
		_, err := s.ApplyTeamChange(ctx, team.CourseID, actor, course.TeamChange{Action: action, TeamID: team.ID, StudentID: target})
		check(err)
	}
	pending := func(team course.Team, owner int64, want ...int64) {
		t.Helper()
		invites, err := svc.ListTeamInvitations(students[owner], team.CourseID, team.ID, false)
		check(err)
		var got []int64
		for _, inv := range invites {
			got = append(got, inv.StudentID)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("%s outgoing %v, want %v", team.Name, got, want)
		}
	}
	incoming := func(cid int64, want ...int64) {
		t.Helper()
		invites, err := svc.ListTeamInvitations(students[3], cid, 0, true)
		check(err)
		var got []int64
		for _, inv := range invites {
			got = append(got, inv.TeamID)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("course %d incoming %v, want %v", cid, got, want)
		}
	}
	change(a, 1, "invite", 3)
	change(b, 2, "invite", 3)
	change(c, 1, "invite", 3)
	change(a, 0, "add", 4)
	_, err := s.ApplyTeamChange(ctx, cid, 3, course.TeamChange{Action: "accept", TeamID: a.ID})
	if !errors.Is(err, course.ErrTeamFull) {
		t.Fatalf("accept full team: %v", err)
	}
	incoming(cid, a.ID, b.ID)
	pending(a, 1, 3)
	pending(b, 2, 3)

	change(a, 4, "leave", 0)
	change(b, 2, "invite", 4)
	change(a, 3, "accept", 0)
	incoming(cid)
	pending(a, 1)
	pending(b, 2, 4)
	change(a, 3, "leave", 0)
	incoming(cid)
	incoming(other, c.ID)
	pending(a, 1)
	pending(b, 2, 4)
	pending(c, 1, 3)
	change(b, 2, "cancel", 4)
	pending(b, 2)

	if db == nil {
		return
	}
	for _, tc := range []struct {
		team, student int64
		want          string
	}{
		{a.ID, 3, "accepted"}, {b.ID, 3, "declined"}, {b.ID, 4, "cancelled"}, {c.ID, 3, "pending"},
	} {
		var status string
		var reviewed sql.NullTime
		err := db.QueryRowContext(ctx, `SELECT status, reviewed_at FROM team_change_requests
   WHERE team_id=$1 AND request_type='invite' AND (payload->>'student_id')::bigint=$2`,
			tc.team, tc.student).Scan(&status, &reviewed)
		check(err)
		if status != tc.want || reviewed.Valid != (tc.want != "pending") {
			t.Errorf("team %d student %d: status %q reviewed %v, want %q", tc.team, tc.student, status, reviewed.Valid, tc.want)
		}
	}
}
