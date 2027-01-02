package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/pkg/auth"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	testpg "github.com/vsamtuc/mcm/internal/testsupport/postgres"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestStoreCRUD(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping postgres integration test in short mode")
	}

	ctx := context.Background()
	pg := testpg.Start(ctx, t)
	db := openDB(t, pg.ConnURI())
	applyMigrations(t, db)

	profID := seedProfessor(t, db)
	store := New(db)

	created, err := store.CreateCourse(ctx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour),
		Code:  "CSC101",
		Title: "Distributed Systems",
		Term:  "Fall 2025",
		Instructors: []course.Instructor{
			{ProfessorID: profID, Role: "primary"},
		},
	})
	if err != nil {
		t.Fatalf("CreateCourse() error = %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("expected created ID to be set")
	}
	if created.Code != "CSC101" || created.Title != "Distributed Systems" {
		t.Fatalf("unexpected course: %+v", created)
	}
	if len(created.Instructors) != 1 || created.Instructors[0].ProfessorID != profID {
		t.Fatalf("expected instructor to be persisted, got %+v", created.Instructors)
	}

	fetched, err := store.GetCourse(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetCourse() error = %v", err)
	}
	if fetched.ID != created.ID || fetched.Code != created.Code {
		t.Fatalf("fetched course mismatch: %+v vs %+v", fetched, created)
	}

	listed, err := store.ListCourses(ctx)
	if err != nil {
		t.Fatalf("ListCourses() error = %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 course, got %d", len(listed))
	}

	newTitle := "Advanced Distributed Systems"
	newTerm := "Winter 2026"
	newCode := "CSC201"
	newInstructors := []course.Instructor{{ProfessorID: profID, Role: "coordinator"}}
	updated, err := store.UpdateCourse(ctx, created.ID, course.UpdateCourseInput{
		Title:       &newTitle,
		Term:        &newTerm,
		Code:        &newCode,
		Instructors: &newInstructors,
	})
	if err != nil {
		t.Fatalf("UpdateCourse() error = %v", err)
	}
	if updated.Title != newTitle || updated.Term != newTerm || updated.Code != newCode {
		t.Fatalf("update did not apply fields: %+v", updated)
	}
	if len(updated.Instructors) != 1 || updated.Instructors[0].Role != "coordinator" {
		t.Fatalf("update did not replace instructors: %+v", updated.Instructors)
	}
	if updated.UpdatedAt.Before(created.UpdatedAt) {
		t.Fatalf("expected updated_at to advance: created=%v updated=%v", created.UpdatedAt, updated.UpdatedAt)
	}

	if err := store.DeleteCourse(ctx, created.ID); err != nil {
		t.Fatalf("DeleteCourse() error = %v", err)
	}
	if _, err := store.GetCourse(ctx, created.ID); !errors.Is(err, course.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestFindProfessorIDBySubject(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping postgres integration test in short mode")
	}
	ctx := context.Background()
	pg := testpg.Start(ctx, t)
	db := openDB(t, pg.ConnURI())
	applyMigrations(t, db)
	store := New(db)
	subject := "00000000-0000-0000-0000-000000000042"
	var expected int64
	if err := db.QueryRow(`INSERT INTO professors (keycloak_id, username) VALUES ($1, 'Test Instructor') RETURNING id`, subject).Scan(&expected); err != nil {
		t.Fatalf("insert professor: %v", err)
	}
	id, err := store.FindProfessorIDBySubject(ctx, subject)
	if err != nil {
		t.Fatalf("FindProfessorIDBySubject() error = %v", err)
	}
	if id != expected {
		t.Fatalf("expected %d, got %d", expected, id)
	}
	if _, err := store.FindProfessorIDBySubject(ctx, "00000000-0000-0000-0000-000000000999"); !errors.Is(err, course.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing subject, got %v", err)
	}
}

func openDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func applyMigrations(t *testing.T, db *sql.DB) {
	t.Helper()
	applyFiles(t, db,
		"0001_init_schema.up.sql",
		"0002_resource_ownership.up.sql",
		"0003_enrollment.up.sql",
		"0004_team_lifecycle.up.sql",
		"0005_resource_engine.up.sql",
		"0006_set_removal.up.sql",
		"0007_provisioners.up.sql",
		"0008_dependencies.up.sql",
		"0009_grant_periods.up.sql",
		"0010_resource_secrets.up.sql",
		"0011_certificate_cache.up.sql",
		"0012_set_names.up.sql",
		"0013_enrollment_password.up.sql",
		"0014_required_set_names.up.sql",
		"0015_team_size_overrides.up.sql",
	)
}

func applyFiles(t *testing.T, db *sql.DB, files ...string) {
	t.Helper()
	for _, file := range files {
		path := filepath.Join("..", "..", "..", "db", "migrations", file)
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read migration %s: %v", file, err)
		}
		if _, err := db.Exec(string(contents)); err != nil {
			t.Fatalf("apply migration %s: %v", file, err)
		}
	}
}

func seedProfessor(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(
		`INSERT INTO professors (keycloak_id, username) VALUES ('00000000-0000-0000-0000-000000000001', 'Ada Lovelace') RETURNING id`,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert professor: %v", err)
	}
	return id
}

func TestLegacyUpgradeAndResourceOwner(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	run := func(path string) {
		t.Helper()
		sql, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	run("testdata/legacy_v1.sql")
	if _, err := db.Exec(`
 INSERT INTO students (keycloak_id,university_id,full_name,email) VALUES ('00000000-0000-0000-0000-000000000022','22','Alex','alex@example.org');
 INSERT INTO courses (code,title,term,add_drop_deadline,team_lock_date) VALUES ('CS1','Intro','Fall',now(),now());
 INSERT INTO course_enrollments (course_id,student_id) VALUES (1,1);`); err != nil {
		t.Fatal(err)
	}
	applyFiles(t, db,
		"0002_resource_ownership.up.sql",
		"0003_enrollment.up.sql",
		"0004_team_lifecycle.up.sql",
		"0005_resource_engine.up.sql",
		"0006_set_removal.up.sql",
		"0007_provisioners.up.sql",
		"0008_dependencies.up.sql",
		"0009_grant_periods.up.sql",
		"0010_resource_secrets.up.sql",
		"0011_certificate_cache.up.sql",
		"0012_set_names.up.sql",
		"0013_enrollment_password.up.sql",
		"0014_required_set_names.up.sql",
		"0015_team_size_overrides.up.sql",
	)
	store := New(db)
	seedProfessor(t, db)
	students, err := store.ListStudents(ctx)
	if err != nil || len(students) != 1 || students[0].FullName != "Alex" {
		t.Fatalf("students %v, error %v", students, err)
	}
	courses, err := store.StudentCourses(ctx, students[0].ID)
	if err != nil || len(courses) != 1 || !courses[0].Active || !courses[0].CreatedAt.Equal(courses[0].UpdatedAt) {
		t.Fatalf("courses %v, error %v", courses, err)
	}
	team, err := store.ApplyTeamChange(ctx, courses[0].ID, 0, course.TeamChange{Action: "create", Name: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyTeamChange(ctx, courses[0].ID, 0, course.TeamChange{Action: "add", TeamID: team.ID, StudentID: students[0].ID}); err != nil {
		t.Fatal(err)
	}
	ids, err := store.StudentTeamIDs(ctx, courses[0].ID, students[0].ID)
	if err != nil || len(ids) != 1 || ids[0] != team.ID {
		t.Fatalf("team IDs %v, error %v", ids, err)
	}
	class, err := store.CreateResourceClass(ctx, resource.ResourceClass{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	set, err := store.CreateResourceSet(ctx, resource.ResourceSet{ResourceClassID: class.ID, CourseID: courses[0].ID, OwnerType: resource.OwnerTypeTeam})
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.CreateResource(ctx, resource.Resource{ResourceSetID: set.ID, OwnerID: team.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateResource(ctx, resource.Resource{ID: r.ID}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetResource(ctx, r.ID)
	if err != nil || got.OwnerID != team.ID {
		t.Fatalf("got %+v, error %v", got, err)
	}
	list, err := store.ListResourcesBySet(ctx, set.ID)
	if err != nil || len(list) != 1 || list[0].OwnerID != team.ID {
		t.Fatalf("list %v, error %v", list, err)
	}
}

func TestUpgradePreservesUnassignedResources(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	applyFiles(t, db, "0001_init_schema.up.sql")
	_, err := db.Exec(`
    INSERT INTO courses (code,title,term,add_drop_deadline,team_lock_date,active) VALUES ('CS1','Intro','Fall',now(),now(),false);
    INSERT INTO resource_classes (name) VALUES ('test');
    INSERT INTO resource_sets (course_id,resource_class_id,owner_type) VALUES (1,1,'Student');
    INSERT INTO resources (resource_set_id,resource_class_id) VALUES (1,1);`)
	if err != nil {
		t.Fatal(err)
	}
	applyFiles(t, db,
		"0002_resource_ownership.up.sql",
		"0003_enrollment.up.sql",
		"0004_team_lifecycle.up.sql",
		"0005_resource_engine.up.sql",
		"0006_set_removal.up.sql",
		"0007_provisioners.up.sql",
		"0008_dependencies.up.sql",
		"0009_grant_periods.up.sql",
		"0010_resource_secrets.up.sql",
		"0011_certificate_cache.up.sql",
		"0012_set_names.up.sql",
		"0013_enrollment_password.up.sql",
		"0014_required_set_names.up.sql",
		"0015_team_size_overrides.up.sql",
	)
	st := New(db)
	r, err := st.GetResource(ctx, 1)
	if err != nil || r.OwnerID != 0 {
		t.Fatalf("legacy resource %+v, error %v", r, err)
	}
	c, err := st.GetCourse(ctx, 1)
	if err != nil || c.Active {
		t.Fatalf("legacy course %+v, error %v", c, err)
	}
	applyFiles(t, db,
		"0015_team_size_overrides.down.sql",
		"0014_required_set_names.down.sql",
		"0013_enrollment_password.down.sql",
		"0012_set_names.down.sql",
		"0011_certificate_cache.down.sql",
		"0010_resource_secrets.down.sql",
		"0009_grant_periods.down.sql",
		"0008_dependencies.down.sql",
		"0007_provisioners.down.sql",
		"0006_set_removal.down.sql",
		"0005_resource_engine.down.sql",
		"0004_team_lifecycle.down.sql",
		"0003_enrollment.down.sql",
		"0002_resource_ownership.down.sql",
		"0002_resource_ownership.up.sql",
	)
}

func TestConcurrentFirstAccess(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	applyMigrations(t, db)
	st := New(db)
	const subject = "00000000-0000-0000-0000-000000000075"
	errs := make(chan error, 16)
	for range 8 {
		go func() { errs <- st.EnsureStudent(ctx, subject, "alex") }()
		go func() { errs <- st.EnsureProfessor(ctx, subject, "alex") }()
	}
	for range 16 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	students, err := st.ListStudents(ctx)
	if err != nil || len(students) != 1 || students[0].FullName != "alex" || students[0].KeycloakID != subject {
		t.Fatalf("students %v %v", students, err)
	}
	professors, err := st.ListProfessors(ctx)
	if err != nil || len(professors) != 1 || professors[0].Name != "alex" || professors[0].KeycloakID != subject {
		t.Fatalf("professors %v %v", professors, err)
	}
}

func TestEnrollmentWindow(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	pg := testpg.Start(ctx, t)
	db := openDB(t, pg.ConnURI())
	applyFiles(t, db, "0001_init_schema.up.sql", "0002_resource_ownership.up.sql")
	if _, err := db.Exec(`INSERT INTO courses (code,title,term,add_drop_deadline,team_lock_date) VALUES ('TEST','Test','Fall',NOW(),NOW())`); err != nil {
		t.Fatal(err)
	}
	applyFiles(t, db,
		"0003_enrollment.up.sql",
		"0004_team_lifecycle.up.sql",
		"0005_resource_engine.up.sql",
		"0006_set_removal.up.sql",
		"0007_provisioners.up.sql",
		"0008_dependencies.up.sql",
		"0009_grant_periods.up.sql",
		"0010_resource_secrets.up.sql",
		"0011_certificate_cache.up.sql",
		"0012_set_names.up.sql",
		"0013_enrollment_password.up.sql",
		"0014_required_set_names.up.sql",
		"0015_team_size_overrides.up.sql",
	)
	s := New(db)
	const sub = "00000000-0000-0000-0000-000000000022"
	if err := s.EnsureStudent(ctx, sub, "alex"); err != nil {
		t.Fatal(err)
	}
	id, err := s.FindStudentIDBySubject(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, 1, id, true, ""); !errors.Is(err, course.ErrEnrollmentClosed) {
		t.Fatalf("old deadline: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if _, err = s.UpdateCourse(ctx, 1, course.UpdateCourseInput{AddDropDeadline: &future}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.SetSelfEnrollment(ctx, 1, id, true, ""); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.CourseRoster(ctx, 1)
	if err != nil || len(list) != 1 || list[0].Username != "alex" {
		t.Fatalf("roster %v: %v", list, err)
	}
	active := false
	if _, err = s.UpdateCourse(ctx, 1, course.UpdateCourseInput{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, 1, id, false, ""); !errors.Is(err, course.ErrEnrollmentClosed) {
		t.Fatalf("inactive: %v", err)
	}
	active = true
	if _, err = s.UpdateCourse(ctx, 1, course.UpdateCourseInput{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, 1, id, false, ""); err != nil {
		t.Fatal(err)
	}
	if mine, err := s.StudentCourses(ctx, id); err != nil || len(mine) != 0 {
		t.Fatalf("courses %v: %v", mine, err)
	}
	admin := auth.WithUser(ctx, auth.User{Subject: "admin", Roles: []string{"admin"}})
	svc := service.New(s)
	protected, err := svc.CreateCourse(admin, course.CreateCourseInput{
		Code: "LAB13", Title: "Lab", Term: "Spring", AddDropDeadline: future, EnrollmentPassword: "first",
	})
	if err != nil || !protected.PasswordRequired {
		t.Fatalf("protected create: %v", err)
	}
	cid := protected.ID
	stored, err := svc.EnrollmentPassword(admin, cid)
	if err != nil || stored != "first" {
		t.Fatal("manager cannot read password")
	}
	if err = s.SetSelfEnrollment(ctx, cid, id, true, ""); !errors.Is(err, course.ErrEnrollmentPassword) {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, cid, id, true, "first"); err != nil {
		t.Fatal(err)
	}
	if err = svc.SetEnrollmentPassword(admin, cid, "second"); err != nil {
		t.Fatal(err)
	}
	if roster, err := s.CourseRoster(ctx, cid); err != nil || len(roster) != 1 {
		t.Fatal("rotation changed roster")
	}
	if err = s.SetSelfEnrollment(ctx, cid, id, false, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, cid, id, true, "first"); !errors.Is(err, course.ErrEnrollmentPassword) {
		t.Fatal(err)
	}
	if err = svc.SetEnrollmentPassword(admin, cid, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, cid, id, true, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteCourse(ctx, cid); err != nil {
		t.Fatal(err)
	}
	applyFiles(t, db,
		"0015_team_size_overrides.down.sql",
		"0014_required_set_names.down.sql",
		"0013_enrollment_password.down.sql",
		"0012_set_names.down.sql",
		"0011_certificate_cache.down.sql",
		"0010_resource_secrets.down.sql",
		"0009_grant_periods.down.sql",
		"0008_dependencies.down.sql",
		"0007_provisioners.down.sql",
		"0006_set_removal.down.sql",
		"0005_resource_engine.down.sql",
		"0004_team_lifecycle.down.sql",
		"0003_enrollment.down.sql",
	)
}

func TestConcurrentTeamInvitations(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	applyMigrations(t, db)
	s := New(db)
	size := 2
	c, err := s.CreateCourse(ctx, course.CreateCourseInput{Code: "CS1", Title: "Systems", Term: "Spring", AddDropDeadline: time.Now().Add(time.Hour), MaxTeamSize: &size})
	if err != nil {
		t.Fatal(err)
	}
	for i, sub := range []string{"00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002", "00000000-0000-0000-0000-000000000003"} {
		if err = s.EnsureStudent(ctx, sub, sub); err != nil {
			t.Fatal(err)
		}
		if err = s.SetSelfEnrollment(ctx, c.ID, int64(i+1), true, ""); err != nil {
			t.Fatal(err)
		}
	}
	team, err := s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{Action: "create", Name: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sid := range []int64{2, 3} {
		if _, err = s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{TeamID: team.ID, Action: "invite", StudentID: sid}); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 2)
	for _, sid := range []int64{2, 3} {
		go func() {
			_, err := s.ApplyTeamChange(ctx, c.ID, sid, course.TeamChange{TeamID: team.ID, Action: "accept"})
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, course.ErrTeamFull) || b == nil && errors.Is(a, course.ErrTeamFull)) {
		t.Fatalf("expected one successful acceptance: %v %v", a, b)
	}
	teams, err := s.ListTeams(ctx, c.ID)
	if err != nil || len(teams) != 1 || len(teams[0].Members) != 2 || len(teams[0].Invitations) != 1 {
		t.Fatalf("state %+v %v", teams, err)
	}
	one := 1
	if _, err = s.UpdateCourse(ctx, c.ID, course.UpdateCourseInput{MaxTeamSize: &one}); !errors.Is(err, course.ErrTeamSize) {
		t.Fatalf("shrink: %v", err)
	}
	if err = s.UnenrollStudent(ctx, c.ID, teams[0].Invitations[0]); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, c.ID, 1, false, ""); err != nil {
		t.Fatal(err)
	}
	teams, err = s.ListTeams(ctx, c.ID)
	if err != nil || len(teams[0].Members) != 1 || len(teams[0].Invitations) != 0 {
		t.Fatalf("after withdrawal %+v %v", teams, err)
	}
}

func TestTeamLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	applyMigrations(t, db)
	s := New(db)
	size := 2
	c, err := s.CreateCourse(ctx, course.CreateCourseInput{Code: "LAB", Title: "Lab", Term: "Spring", TeamPolicy: course.ApprovalPolicy, MinTeamSize: &size, MaxTeamSize: &size, AddDropDeadline: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	for i, sub := range []string{"00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002", "00000000-0000-0000-0000-000000000003"} {
		if err = s.EnsureStudent(ctx, sub, sub); err != nil {
			t.Fatal(err)
		}
		if err = s.SetSelfEnrollment(ctx, c.ID, int64(i+1), true, ""); err != nil {
			t.Fatal(err)
		}
	}
	team, err := s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{Action: "create", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	change := func(actor int64, action string, sid int64, want string) {
		t.Helper()
		updated, err := s.ApplyTeamChange(ctx, c.ID, actor, course.TeamChange{Action: action, TeamID: team.ID, StudentID: sid, ReplacementID: 3})
		if err != nil || updated.Status != want {
			t.Fatalf("%s: %+v %v", action, updated, err)
		}
	}
	change(0, "add", 2, "forming")
	change(1, "ready", 0, "forming")
	change(2, "ready", 0, "pending")
	if err = s.SetSelfEnrollment(ctx, c.ID, 1, false, ""); !errors.Is(err, course.ErrTeamWithdrawal) {
		t.Fatalf("withdraw: %v", err)
	}
	change(0, "reject", 0, "forming")
	change(2, "ready", 0, "forming")
	change(1, "ready", 0, "pending")
	class, err := s.CreateResourceClass(ctx, resource.ResourceClass{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	set, err := s.CreateResourceSet(ctx, resource.ResourceSet{ResourceClassID: class.ID, CourseID: c.ID, OwnerType: resource.OwnerTypeTeam})
	if err != nil {
		t.Fatal(err)
	}
	r := resource.Resource{ResourceSetID: set.ID, OwnerID: team.ID}
	if _, err = s.AcquireGrant(ctx, c.ID, 1, team.ID, r, nil); !errors.Is(err, course.ErrFinalizedOnly) {
		t.Fatal(err)
	}
	change(0, "approve", 0, "finalized")
	if rs, err := s.ListResourcesBySet(ctx, set.ID); err != nil || len(rs) != 0 {
		t.Fatal("automatic allocation")
	}
	build := func(
		_ int64,
		_ course.Course,
		info resource.TeamInfo,
		_ resource.StudentInfo,
		_ map[string]resource.Resource,
		_ map[string]bool,
	) (json.RawMessage, error) {
		want := []resource.StudentInfo{{ID: 1, Username: "00000000-0000-0000-0000-000000000001"}, {ID: 2, Username: "00000000-0000-0000-0000-000000000002"}}
		if !slices.Equal(info.Members, want) {
			t.Errorf("member snapshot = %+v, want %+v", info.Members, want)
		}
		return json.RawMessage(`{}`), nil
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.AcquireGrant(ctx, c.ID, 1, team.ID, r, build); results <- err }()
	}
	x, y := <-results, <-results
	if !(x == nil && errors.Is(y, resource.ErrLimit) || y == nil && errors.Is(x, resource.ErrLimit)) {
		t.Fatalf("concurrent acquisitions: %v, %v", x, y)
	}
	items, err := s.ListResourcesBySet(ctx, set.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("allocations: %v, %v", items, err)
	}
	owned := items[0]
	if err = s.DeleteCourse(ctx, c.ID); !errors.Is(err, course.ErrTeamResources) {
		t.Fatalf("course deletion: %v", err)
	}
	change(0, "replace", 2, "finalized")
	if _, err = s.AcquireGrant(ctx, c.ID, 2, team.ID, r, nil); !errors.Is(err, course.ErrForbidden) {
		t.Fatal(err)
	}
	if _, err = s.ApplyTeamChange(ctx, c.ID, 0, course.TeamChange{TeamID: team.ID, Action: "disband"}); !errors.Is(err, course.ErrTeamResources) {
		t.Fatal(err)
	}
	if err = s.DeleteResource(ctx, owned.ID); err != nil {
		t.Fatal(err)
	}
	change(0, "disband", 0, "disbanded")
	if ids, err := s.StudentTeamIDs(ctx, c.ID, 1); err != nil || len(ids) > 0 {
		t.Fatal("stale membership")
	}
	replacement, err := s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{Action: "create", Name: "a"})
	if err != nil || replacement.ID == team.ID {
		t.Fatalf("replacement: %+v %v", replacement, err)
	}
}

func TestConcurrentClassRegistration(t *testing.T) {
	if testing.Short() {
		t.Skip("requires postgres")
	}
	ctx := t.Context()
	pg := testpg.Start(ctx, t)
	db := openDB(t, pg.ConnURI())
	applyMigrations(t, db)
	st := New(db)
	class := resource.ResourceClass{Name: "demo", Version: "v1"}
	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- st.EnsureResourceClass(ctx, class) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.ListResourceClasses(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("classes %v: %v", all, err)
	}
	class.Description = "changed"
	if err := st.EnsureResourceClass(ctx, class); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetResourceClass(ctx, all[0].ID)
	if err != nil || got.Description != class.Description {
		t.Fatalf("class %v: %v", got, err)
	}
}

func TestProvisionerWorkAcrossReplicas(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	pg := testpg.Start(ctx, t)
	db := openDB(t, pg.ConnURI())
	applyMigrations(t, db)
	a := New(db)
	b := New(openDB(t, pg.ConnURI()))
	err := a.WithProvisioner(ctx, 1, func() error {
		if err := b.WithProvisioner(ctx, 1, func() error { t.Fatal("same provisioner overlapped"); return nil }); err != nil {
			return err
		}
		ran := false
		err := b.WithProvisioner(ctx, 2, func() error { ran = true; return nil })
		if !ran {
			t.Fatal("different provisioner blocked")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	if err = b.WithProvisioner(ctx, 1, func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatal("lock leaked", err)
	}
	registry, err := driver.New(driver.Demo{})
	if err != nil {
		t.Fatal(err)
	}
	if err = registry.Sync(ctx, a); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(a, nil, registry)
	admin := auth.WithUser(ctx, auth.User{Subject: "admin", Roles: []string{"admin"}})
	c, err := svc.CreateCourse(admin, course.CreateCourseInput{Code: "TEST", Title: "Lab", Term: "Spring", AddDropDeadline: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	alice := auth.WithUser(ctx, auth.User{Subject: "00000000-0000-0000-0000-000000000001", Username: "alice", Roles: []string{"student"}})
	if err = svc.EnsureProfile(alice); err != nil {
		t.Fatal(err)
	}
	if err = svc.SetMyEnrollment(alice, c.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	team, err := svc.CreateTeam(alice, course.CreateTeamInput{CourseID: c.ID, Name: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ChangeTeam(alice, c.ID, course.TeamChange{Action: "ready", TeamID: team.ID}); err != nil {
		t.Fatal(err)
	}
	set, err := svc.CreateResourceSet(admin, c.ID, "", 1, 0, resource.OwnerTypeTeam, map[string]interface{}{"prefix": "lab"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.AllocateResource(alice, set.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	due, err := b.DueResources(ctx, time.Now())
	if err != nil || len(due) != 1 || due[0].ID != item.ID {
		t.Fatal(due, err)
	}
	other := service.NewWithDrivers(b, nil, registry)
	if err = other.ProcessResource(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	active, err := a.GetResource(ctx, item.ID)
	if err != nil || active.Phase != resource.Active || active.NextAttempt != nil || !strings.Contains(string(active.Status), "Applied") || !strings.Contains(string(active.Spec), "lab-") {
		t.Fatal(active, err)
	}
	if err = svc.ReleaseResource(admin, item.ID); err != nil {
		t.Fatal(err)
	}
	// An old apply result must not overwrite newer deletion intent.
	if err = b.SaveProgress(ctx, active); err != nil {
		t.Fatal(err)
	}
	if err = other.ProcessResource(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.GetResource(ctx, item.ID); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestUpgradeDemoAllocation(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	applyFiles(t, db, "0001_init_schema.up.sql", "0002_resource_ownership.up.sql", "0003_enrollment.up.sql", "0004_team_lifecycle.up.sql")
	a := New(db)
	// Seed the version 4 schema without relying on today's course columns.
	var cid int64
	err := db.QueryRowContext(ctx, `
 INSERT INTO courses(code,title,term,add_drop_deadline)
 VALUES ('UP','Lab','Spring',now()+interval '1 hour') RETURNING id`).Scan(&cid)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `WITH class AS (
 INSERT INTO resource_classes(name,version) VALUES('demo','v1') RETURNING id
 ), seed AS (
 INSERT INTO resource_sets(course_id,resource_class_id,owner_type,spec)
 SELECT $1,id,'Team','{"limit":2}' FROM class RETURNING id,resource_class_id
 )
 INSERT INTO resources(resource_set_id,resource_class_id,owner_id,status)
 SELECT id,resource_class_id,7,'{"name":"demo-1","phase":"ready"}' FROM seed`, cid)
	if err != nil {
		t.Fatal(err)
	}
	applyFiles(t, db,
		"0005_resource_engine.up.sql",
		"0006_set_removal.up.sql",
		"0007_provisioners.up.sql",
		"0008_dependencies.up.sql",
		"0009_grant_periods.up.sql",
		"0010_resource_secrets.up.sql",
		"0011_certificate_cache.up.sql",
		"0012_set_names.up.sql",
		"0013_enrollment_password.up.sql",
	)
	_, err = db.ExecContext(ctx, `
 INSERT INTO resource_sets(course_id,resource_class_id,owner_type,name,provisioner_id)
 SELECT course_id,resource_class_id,owner_type,'demo',provisioner_id FROM resource_sets WHERE id=1`)
	if err != nil {
		t.Fatal(err)
	}
	applyFiles(t, db, "0014_required_set_names.up.sql")
	if set, err := a.GetResourceSet(ctx, 1); err != nil || set.Name != "demo-2" {
		t.Fatalf("backfill: %q, %v", set.Name, err)
	}
	if set, err := a.GetResourceSet(ctx, 1); err != nil || set.ProvisionerID != 1 {
		t.Fatal("demo binding changed", set, err)
	}
	r, err := a.GetResource(ctx, 1)
	if err != nil || r.OwnerID != 7 || r.NextAttempt != nil || r.Phase != resource.Active {
		t.Fatal(r, err)
	}
	reg, err := driver.New(driver.Demo{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(a, nil, reg)
	admin := auth.WithUser(ctx, auth.User{Subject: "admin", Roles: []string{"admin"}})
	if err = svc.ReleaseResource(admin, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = svc.ProcessResource(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.GetResource(ctx, 1); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRemoveResourceSet(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := t.Context()
	db := openDB(t, testpg.Start(ctx, t).ConnURI())
	applyMigrations(t, db)
	st := New(db)
	reg, err := driver.New(driver.Demo{})
	if err != nil {
		t.Fatal(err)
	}
	if err = reg.Sync(ctx, st); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(st, nil, reg)
	admin := auth.WithUser(ctx, auth.User{Subject: "admin", Roles: []string{"admin"}})
	c, err := svc.CreateCourse(admin, course.CreateCourseInput{Code: "LAB", Title: "Lab", Term: "Spring", AddDropDeadline: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	target, err := svc.CreateProvisioner(admin, resource.ProvisionerInput{Name: "lab", Type: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.CheckProvisioner(admin, 0); err != nil {
		t.Fatal(err)
	}
	if err = svc.UpdateProvisioner(admin, target.ID, resource.ProvisionerInput{Spec: []byte(`{"unhealthy":true}`)}); err != nil {
		t.Fatal(err)
	}
	if err = svc.CheckProvisioner(admin, target.ID); !errors.Is(err, resource.ErrUnhealthy) {
		t.Fatal(err)
	}
	if err = svc.UpdateProvisioner(admin, target.ID, resource.ProvisionerInput{Spec: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	makeSet := func() resource.ResourceSet {
		set, err := svc.CreateResourceSet(admin, c.ID, "", 1, target.ID, resource.OwnerTypeTeam, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return set
	}
	set, other := makeSet(), makeSet()
	if err = svc.DeleteProvisioner(admin, target.ID); !errors.Is(err, resource.ErrInUse) {
		t.Fatal(err)
	}
	var users []context.Context
	for i, name := range []string{"alice", "bob"} {
		sub := []string{"00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"}[i]
		u := auth.WithUser(ctx, auth.User{Subject: sub, Username: name, Roles: []string{"student"}})
		users = append(users, u)
		if err = svc.EnsureProfile(u); err != nil {
			t.Fatal(err)
		}
		if err = svc.SetMyEnrollment(u, c.ID, true, ""); err != nil {
			t.Fatal(err)
		}
		team, err := svc.CreateTeam(u, course.CreateTeamInput{CourseID: c.ID, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = svc.ChangeTeam(u, c.ID, course.TeamChange{Action: "ready", TeamID: team.ID}); err != nil {
			t.Fatal(err)
		}
		r, err := svc.AllocateResource(u, set.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err = svc.ProcessResource(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			if err = svc.ReleaseResource(admin, r.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = db.ExecContext(ctx, "DELETE FROM resource_sets WHERE id=$1", set.ID); err == nil {
		t.Fatal("database cascaded an unconfirmed cleanup")
	}
	one := 1
	if err = svc.RemoveResourceSet(admin, c.ID, set.ID, resource.Removal{Expected: &one}); !errors.Is(err, resource.ErrSetChanged) {
		t.Fatal(err)
	}
	if err = st.RemoveResourceSet(ctx, c.ID+1, set.ID, resource.Removal{}); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal(err)
	}
	two := 2
	if err = svc.RemoveResourceSet(admin, c.ID, set.ID, resource.Removal{Expected: &two}); err != nil {
		t.Fatal(err)
	}
	if err = svc.RemoveResourceSet(admin, c.ID, set.ID, resource.Removal{}); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListResourcesBySet(ctx, set.ID)
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	for _, item := range items {
		if item.DesiredState != resource.Absent || item.Generation != 2 || item.NextAttempt == nil {
			t.Fatalf("bad delete intent: %+v", item)
		}
	}
	if err = svc.ProcessResource(ctx, items[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.AllocateResource(users[0], set.ID, nil); !errors.Is(err, resource.ErrSetDeleting) {
		t.Fatal(err)
	}
	sets, err := st.ListResourceSetsByCourse(ctx, c.ID)
	if err != nil || len(sets) != 2 || !sets[0].Deleting || sets[0].AllocationCount != 1 {
		t.Fatal(sets, err)
	}
	if err = svc.ProcessResource(ctx, items[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.GetResourceSet(ctx, set.ID); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = st.GetResourceSet(ctx, other.ID); err != nil {
		t.Fatal("unrelated set removed", err)
	}

	// Race an empty-set removal with acquisition. A successful acquisition
	// must be queued for cleanup. If removal wins, no orphan may appear.
	for range 5 {
		target := makeSet()
		result := make(chan error, 1)
		go func() { result <- svc.RemoveResourceSet(admin, c.ID, target.ID, resource.Removal{}) }()
		r, acquireErr := svc.AllocateResource(users[0], target.ID, nil)
		if err = <-result; err != nil {
			t.Fatal(err)
		}
		if acquireErr == nil {
			if err = svc.ProcessResource(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(acquireErr, course.ErrForbidden) && !errors.Is(acquireErr, resource.ErrNotFound) {
			t.Fatal(acquireErr)
		}
		if _, err = st.GetResourceSet(ctx, target.ID); !errors.Is(err, resource.ErrNotFound) {
			t.Fatal("orphaned set", err)
		}
	}
	if err = svc.RemoveResourceSet(admin, c.ID, other.ID, resource.Removal{}); err != nil {
		t.Fatal(err)
	}
	if err = svc.DeleteProvisioner(admin, target.ID); err != nil {
		t.Fatal(err)
	}
	if err = svc.CheckProvisioner(admin, target.ID); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal(err)
	}
}
