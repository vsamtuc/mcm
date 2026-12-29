package postgres

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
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
	applyFiles(t, db, "0001_init_schema.up.sql", "0002_resource_ownership.up.sql", "0003_enrollment.up.sql", "0004_team_lifecycle.up.sql")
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
	applyFiles(t, db, "0002_resource_ownership.up.sql", "0003_enrollment.up.sql", "0004_team_lifecycle.up.sql")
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
	team, err := store.ApplyTeamChange(ctx, courses[0].ID, 0, course.TeamChange{Action: "create", Name: "Alpha"})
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
	applyFiles(t, db, "0002_resource_ownership.up.sql", "0003_enrollment.up.sql", "0004_team_lifecycle.up.sql")
	st := New(db)
	r, err := st.GetResource(ctx, 1)
	if err != nil || r.OwnerID != 0 {
		t.Fatalf("legacy resource %+v, error %v", r, err)
	}
	c, err := st.GetCourse(ctx, 1)
	if err != nil || c.Active {
		t.Fatalf("legacy course %+v, error %v", c, err)
	}
	applyFiles(t, db, "0004_team_lifecycle.down.sql", "0003_enrollment.down.sql", "0002_resource_ownership.down.sql", "0002_resource_ownership.up.sql")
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
	applyFiles(t, db, "0003_enrollment.up.sql", "0004_team_lifecycle.up.sql")
	s := New(db)
	const sub = "00000000-0000-0000-0000-000000000022"
	if err := s.EnsureStudent(ctx, sub, "alex"); err != nil {
		t.Fatal(err)
	}
	id, err := s.FindStudentIDBySubject(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, 1, id, true); !errors.Is(err, course.ErrEnrollmentClosed) {
		t.Fatalf("old deadline: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if _, err = s.UpdateCourse(ctx, 1, course.UpdateCourseInput{AddDropDeadline: &future}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.SetSelfEnrollment(ctx, 1, id, true); err != nil {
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
	if err = s.SetSelfEnrollment(ctx, 1, id, false); !errors.Is(err, course.ErrEnrollmentClosed) {
		t.Fatalf("inactive: %v", err)
	}
	active = true
	if _, err = s.UpdateCourse(ctx, 1, course.UpdateCourseInput{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSelfEnrollment(ctx, 1, id, false); err != nil {
		t.Fatal(err)
	}
	if mine, err := s.StudentCourses(ctx, id); err != nil || len(mine) != 0 {
		t.Fatalf("courses %v: %v", mine, err)
	}
	applyFiles(t, db, "0004_team_lifecycle.down.sql", "0003_enrollment.down.sql")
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
		if err = s.SetSelfEnrollment(ctx, c.ID, int64(i+1), true); err != nil {
			t.Fatal(err)
		}
	}
	team, err := s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{Action: "create", Name: "Alpha"})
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
	if err = s.SetSelfEnrollment(ctx, c.ID, 1, false); err != nil {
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
		if err = s.SetSelfEnrollment(ctx, c.ID, int64(i+1), true); err != nil {
			t.Fatal(err)
		}
	}
	team, err := s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{Action: "create", Name: "A"})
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
	if err = s.SetSelfEnrollment(ctx, c.ID, 1, false); !errors.Is(err, course.ErrTeamWithdrawal) {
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
	if _, err = s.AcquireTeamResource(ctx, c.ID, 1, r); !errors.Is(err, course.ErrFinalizedOnly) {
		t.Fatal(err)
	}
	change(0, "approve", 0, "finalized")
	if rs, err := s.ListResourcesBySet(ctx, set.ID); err != nil || len(rs) != 0 {
		t.Fatal("automatic allocation")
	}
	owned, err := s.AcquireTeamResource(ctx, c.ID, 1, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteCourse(ctx, c.ID); !errors.Is(err, course.ErrTeamResources) {
		t.Fatalf("course deletion: %v", err)
	}
	change(0, "replace", 2, "finalized")
	if _, err = s.AcquireTeamResource(ctx, c.ID, 2, r); !errors.Is(err, course.ErrForbidden) {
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
	replacement, err := s.ApplyTeamChange(ctx, c.ID, 1, course.TeamChange{Action: "create", Name: "A"})
	if err != nil || replacement.ID == team.ID {
		t.Fatalf("replacement: %+v %v", replacement, err)
	}
}
