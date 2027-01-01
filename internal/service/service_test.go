package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	memorystore "github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

func TestServiceCreateRequiresAuthentication(t *testing.T) {
	st := &stubStore{}
	svc := New(st)
	if _, err := svc.CreateCourse(context.Background(), course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS101", Title: "Intro", Term: "Fall"}); !errors.Is(err, course.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated, got %v", err)
	}
	if st.createCalled {
		t.Fatalf("store.CreateCourse should not be called when unauthorized")
	}
}

func TestServiceCreateRequiresPrivilegedRole(t *testing.T) {
	st := &stubStore{}
	svc := New(st)
	ctx := auth.WithUser(context.Background(), auth.User{Roles: []string{"user"}})
	if _, err := svc.CreateCourse(ctx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS101", Title: "Intro", Term: "Fall"}); !errors.Is(err, course.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if st.createCalled {
		t.Fatalf("store.CreateCourse should not be called when forbidden")
	}
}

func TestServiceCreateAllowsAdmin(t *testing.T) {
	st := &stubStore{}
	svc := New(st)
	ctx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	created, err := svc.CreateCourse(ctx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS101", Title: "Intro", Term: "Fall"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !st.createCalled {
		t.Fatalf("expected store.CreateCourse to be called")
	}
	if created.Code != "CS101" || created.ID != 1 {
		t.Fatalf("unexpected course returned: %+v", created)
	}
}

func TestAddCourseInstructorByAdmin(t *testing.T) {
	st := memorystore.New()
	svc := New(st)
	ctx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	created, err := svc.CreateCourse(ctx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS101", Title: "Intro", Term: "Fall"})
	if err != nil {
		t.Fatalf("CreateCourse() error = %v", err)
	}
	updated, err := svc.AddCourseInstructor(ctx, created.ID, course.Instructor{ProfessorID: 10, Role: "coordinator"})
	if err != nil {
		t.Fatalf("AddCourseInstructor() error = %v", err)
	}
	if len(updated.Instructors) != 1 || updated.Instructors[0].ProfessorID != 10 {
		t.Fatalf("expected instructor to be added, got %+v", updated.Instructors)
	}
}

func TestAddCourseInstructorRequiresPrimaryInstructor(t *testing.T) {
	st := memorystore.New()
	st.SeedProfessor("primary-subject", 42)
	svc := New(st)
	adminCtx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	created, err := svc.CreateCourse(adminCtx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour),
		Code:        "CS201",
		Title:       "Data Structures",
		Term:        "Spring",
		Instructors: []course.Instructor{{ProfessorID: 42, Role: "primary"}},
	})
	if err != nil {
		t.Fatalf("CreateCourse() error = %v", err)
	}
	primaryCtx := auth.WithUser(context.Background(), auth.User{Roles: []string{"professor"}, Subject: "primary-subject"})
	updated, err := svc.AddCourseInstructor(primaryCtx, created.ID, course.Instructor{ProfessorID: 43, Role: "assistant"})
	if err != nil {
		t.Fatalf("AddCourseInstructor() error = %v", err)
	}
	if len(updated.Instructors) != 2 {
		t.Fatalf("expected two instructors, got %d", len(updated.Instructors))
	}
}

func TestAddCourseInstructorRejectsNonPrimaryInstructor(t *testing.T) {
	st := memorystore.New()
	st.SeedProfessor("assistant-subject", 51)
	svc := New(st)
	adminCtx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	created, err := svc.CreateCourse(adminCtx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour),
		Code:        "CS301",
		Title:       "Algorithms",
		Term:        "Fall",
		Instructors: []course.Instructor{{ProfessorID: 51, Role: "assistant"}},
	})
	if err != nil {
		t.Fatalf("CreateCourse() error = %v", err)
	}
	assistantCtx := auth.WithUser(context.Background(), auth.User{Roles: []string{"professor"}, Subject: "assistant-subject"})
	if _, err := svc.AddCourseInstructor(assistantCtx, created.ID, course.Instructor{ProfessorID: 52, Role: "assistant"}); !errors.Is(err, course.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
}

func TestRemoveCourseInstructorByPrimary(t *testing.T) {
	st := memorystore.New()
	st.SeedProfessor("primary-subject", 61)
	svc := New(st)
	adminCtx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	created, err := svc.CreateCourse(adminCtx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour),
		Code:  "CS401",
		Title: "Operating Systems",
		Term:  "Winter",
		Instructors: []course.Instructor{
			{ProfessorID: 61, Role: "primary"},
			{ProfessorID: 62, Role: "assistant"},
		},
	})
	if err != nil {
		t.Fatalf("CreateCourse() error = %v", err)
	}
	primaryCtx := auth.WithUser(context.Background(), auth.User{Roles: []string{"professor"}, Subject: "primary-subject"})
	updated, err := svc.RemoveCourseInstructor(primaryCtx, created.ID, 62)
	if err != nil {
		t.Fatalf("RemoveCourseInstructor() error = %v", err)
	}
	if len(updated.Instructors) != 1 || updated.Instructors[0].ProfessorID != 61 {
		t.Fatalf("expected assistant to be removed, got %+v", updated.Instructors)
	}
}

type stubStore struct {
	resource.WorkStore
	createCalled bool
}

var _ store.Store = (*stubStore)(nil)

func (s *stubStore) ListCourses(ctx context.Context) ([]course.Course, error) {
	return nil, nil
}

func (s *stubStore) UpdateCourseActive(ctx context.Context, id int64, active bool) (course.Course, error) {
	return course.Course{}, nil
}

func (s *stubStore) ListProfessors(ctx context.Context) ([]course.Professor, error) {
	return nil, nil
}

func (s *stubStore) ProfessorCourses(ctx context.Context, professorID int64) ([]course.Course, error) {
	return nil, nil
}

func (s *stubStore) GetCourse(ctx context.Context, id int64) (course.Course, error) {
	return course.Course{}, course.ErrNotFound
}

func (*stubStore) ImportCourse(context.Context, course.CreateCourseInput, bool, []resource.ResourceSet) (course.Course, error) {
	panic("unexpected")
}
func (s *stubStore) CreateCourse(ctx context.Context, input course.CreateCourseInput) (course.Course, error) {
	s.createCalled = true
	return course.Course{ID: 1, Code: input.Code, Title: input.Title, Term: input.Term}, nil
}

func (s *stubStore) UpdateCourse(ctx context.Context, id int64, input course.UpdateCourseInput) (course.Course, error) {
	return course.Course{}, nil
}

func (s *stubStore) DeleteCourse(ctx context.Context, id int64) error {
	return nil
}

func (s *stubStore) FindProfessorIDBySubject(ctx context.Context, subject string) (int64, error) {
	return 0, course.ErrNotFound
}

func (s *stubStore) ListStudents(ctx context.Context) ([]course.Student, error) {
	return nil, nil
}

func (s *stubStore) StudentCourses(ctx context.Context, studentID int64) ([]course.Course, error) {
	return nil, nil
}

func (s *stubStore) EnrollStudent(ctx context.Context, courseID int64, studentID int64) error {
	return nil
}

func (s *stubStore) UnenrollStudent(ctx context.Context, courseID int64, studentID int64) error {
	return nil
}

func (s *stubStore) GetTeam(ctx context.Context, teamID int64) (course.Team, error) {
	return course.Team{}, course.ErrNotFound
}

func (s *stubStore) ListTeams(ctx context.Context, courseID int64) ([]course.Team, error) {
	return nil, nil
}

func (*stubStore) ApplyTeamChange(context.Context, int64, int64, course.TeamChange) (course.Team, error) {
	panic("unexpected team change")
}

func (s *stubStore) CreateResourceClass(ctx context.Context, rc resource.ResourceClass) (resource.ResourceClass, error) {
	return rc, nil
}

func (s *stubStore) GetResourceClass(ctx context.Context, id int64) (resource.ResourceClass, error) {
	return resource.ResourceClass{}, nil
}

func (s *stubStore) ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error) {
	return nil, nil
}

func (s *stubStore) UpdateResourceClass(ctx context.Context, rc resource.ResourceClass) error {
	return nil
}

func (s *stubStore) DeleteResourceClass(ctx context.Context, id int64) error {
	return nil
}

func (s *stubStore) CreateResourceSet(ctx context.Context, rs resource.ResourceSet) (resource.ResourceSet, error) {
	return rs, nil
}

func (s *stubStore) GetResourceSet(ctx context.Context, id int64) (resource.ResourceSet, error) {
	return resource.ResourceSet{}, nil
}

func (s *stubStore) ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error) {
	return nil, nil
}

func (s *stubStore) ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error) {
	return nil, nil
}

func (*stubStore) RenameResourceSet(context.Context, int64, int64, string) error {
	panic("unexpected rename")
}
func (s *stubStore) UpdateResourceSet(ctx context.Context, rs resource.ResourceSet) error {
	return nil
}

func (s *stubStore) RemoveResourceSet(ctx context.Context, courseID, id int64, opts resource.Removal) error {
	return nil
}

func (s *stubStore) CreateResource(ctx context.Context, r resource.Resource) (resource.Resource, error) {
	return r, nil
}

func (s *stubStore) GetResource(ctx context.Context, id int64) (resource.Resource, error) {
	return resource.Resource{}, nil
}

func (s *stubStore) ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error) {
	return nil, nil
}

func (s *stubStore) UpdateResource(ctx context.Context, r resource.Resource) error {
	return nil
}

func (s *stubStore) DeleteResource(ctx context.Context, id int64) error {
	return nil
}

func (s *stubStore) FindStudentIDBySubject(ctx context.Context, subject string) (int64, error) {
	return 0, course.ErrNotFound
}

func TestCourseManagementScope(t *testing.T) {
	st := memorystore.New()
	st.SeedProfessor("primary", 1)
	st.SeedProfessor("other", 2)
	svc := New(st)
	primary := auth.WithUser(context.Background(), auth.User{Subject: "primary", Roles: []string{"professor"}})
	c, err := svc.CreateCourse(primary, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS1", Title: "Intro", Term: "Fall"})
	if err != nil {
		t.Fatal(err)
	}
	team, err := svc.CreateTeam(primary, course.CreateTeamInput{CourseID: c.ID, Name: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, subject, role string
		want                error
	}{
		{"student with professor mapping", "primary", "student", course.ErrForbidden},
		{"unassigned professor", "other", "professor", course.ErrForbidden},
		{"primary", "primary", "professor", nil},
		{"admin", "admin", "admin", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := auth.WithUser(context.Background(), auth.User{Subject: tc.subject, Roles: []string{tc.role}})
			title := "Updated"
			_, err := svc.UpdateCourse(ctx, c.ID, course.UpdateCourseInput{Title: &title})
			if !errors.Is(err, tc.want) {
				t.Fatalf("update: %v", err)
			}
			_, err = svc.SetCourseInactive(ctx, c.ID)
			if !errors.Is(err, tc.want) {
				t.Fatalf("deactivate: %v", err)
			}
			teamName := "updated"
			_, err = svc.UpdateTeam(ctx, team.ID, course.UpdateTeamInput{Name: &teamName})
			if !errors.Is(err, tc.want) {
				t.Fatalf("team: %v", err)
			}
		})
	}
	if _, err := svc.UpdateCourse(context.Background(), c.ID, course.UpdateCourseInput{}); !errors.Is(err, course.ErrUnauthenticated) {
		t.Fatal(err)
	}
}

type memberProbe struct {
	driver.Demo
	check func([]driver.StudentInfo)
}

func (d memberProbe) BuildSpec(ctx context.Context, in driver.SpecInput) (json.RawMessage, error) {
	if in.Team != nil {
		d.check(in.Team.Members)
	}
	return d.Demo.BuildSpec(ctx, in)
}

func TestResourceOwnerScope(t *testing.T) {
	st := memorystore.New()
	var snapshot []driver.StudentInfo
	reg, err := driver.New(memberProbe{check: func(m []driver.StudentInfo) { snapshot = m }})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewWithDrivers(st, nil, reg)
	ctx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	c, err := svc.CreateCourse(ctx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS1", Title: "Intro", Term: "Fall"})
	if err != nil {
		t.Fatal(err)
	}
	team, err := svc.CreateTeam(ctx, course.CreateTeamInput{CourseID: c.ID, Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	st.SeedStudent(team.ID, "student", "Alex")
	student := auth.WithUser(context.Background(), auth.User{Subject: "student", Roles: []string{"student"}})
	class, err := st.CreateResourceClass(ctx, driver.Demo{}.Class())
	if err != nil {
		t.Fatal(err)
	}
	personal, err := svc.CreateResourceSet(ctx, c.ID, "", class.ID, 0, resource.OwnerTypeStudent, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := svc.CreateResourceSet(ctx, c.ID, "", class.ID, 0, resource.OwnerTypeTeam, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AllocateResource(student, personal.ID, nil); !errors.Is(err, course.ErrForbidden) {
		t.Fatalf("unenrolled: %v", err)
	}
	if _, err := svc.EnrollStudentInCourse(ctx, c.ID, team.ID); err != nil {
		t.Fatal(err)
	}
	mine, err := svc.AllocateResource(student, personal.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.AllocateResourceForOwner(ctx, shared.ID, team.ID, nil); !errors.Is(err, course.ErrForbidden) {
		t.Fatal(err)
	}
	st.SeedStudent(42, "teammate", "Bob")
	peer := auth.WithUser(context.Background(), auth.User{Subject: "teammate", Roles: []string{"student"}})
	if err = svc.SetMyEnrollment(peer, c.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.TeamAddMember(ctx, team.ID, 42); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.AllocateResource(peer, shared.ID, nil); !errors.Is(err, course.ErrFinalizedOnly) {
		t.Fatalf("forming: %v", err)
	}
	if _, err = svc.ChangeTeam(peer, c.ID, course.TeamChange{Action: "ready", TeamID: team.ID}); err != nil {
		t.Fatal(err)
	}
	if rs, err := svc.ListResourcesByTeam(ctx, team.ID); err != nil || len(rs) != 0 {
		t.Fatal("unexpected automatic resource")
	}
	theirs, err := svc.AllocateResource(peer, shared.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListResourcesByStudent(student, team.ID)
	if err != nil || len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("student: %v %v", list, err)
	}
	if err := svc.DeleteTeam(ctx, team.ID); !errors.Is(err, course.ErrTeamResources) {
		t.Fatalf("delete team owning resources: %v", err)
	}
	list, err = svc.ListResourcesByTeam(ctx, team.ID)
	if err != nil || len(list) != 1 || list[0].ID != theirs.ID {
		t.Fatalf("team: %v %v", list, err)
	}
	if _, err := svc.GetResource(student, theirs.ID); !errors.Is(err, course.ErrForbidden) {
		t.Fatalf("unrelated team: %v", err)
	}
	if err := svc.ReleaseResource(student, theirs.ID); !errors.Is(err, course.ErrForbidden) {
		t.Fatalf("non-member release: %v", err)
	}
	if _, err := svc.TeamAddMember(ctx, team.ID, team.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snapshot, []driver.StudentInfo{{ID: 42, Username: "Bob"}}) {
		t.Fatalf("acquisition snapshot changed: %+v", snapshot)
	}
	list, err = svc.ListCourseResources(student, c.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("member: %v %v", list, err)
	}
	if _, err := svc.GetResource(student, theirs.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseResource(student, theirs.ID); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func (s *stubStore) StudentTeamIDs(ctx context.Context, courseID, studentID int64) ([]int64, error) {
	return nil, nil
}

func (s *stubStore) EnsureProfessor(context.Context, string, string) error { return nil }
func (s *stubStore) EnsureStudent(context.Context, string, string) error   { return nil }

func (*stubStore) EnrollmentPassword(context.Context, int64) (string, error)  { panic("unexpected") }
func (*stubStore) SetEnrollmentPassword(context.Context, int64, string) error { panic("unexpected") }
func (*stubStore) SetSelfEnrollment(context.Context, int64, int64, bool, string) error {
	panic("unexpected enrollment")
}
func (*stubStore) CourseRoster(context.Context, int64) ([]course.RosterEntry, error) {
	panic("unexpected roster")
}

func (*stubStore) AcquireGrant(context.Context, int64, int64, int64, resource.Resource, store.BuildGrantSpec) (resource.Resource, error) {
	panic("unexpected team allocation")
}

type failingDriver struct{ driver.Demo }

func (failingDriver) Apply(context.Context, driver.OperationInput) (driver.Result, error) {
	return driver.Result{}, errors.New("private provider details")
}
func (failingDriver) Delete(context.Context, driver.OperationInput) (driver.Result, error) {
	return driver.Result{}, errors.New("private provider details")
}

func TestDriverFailureRetainsOwnership(t *testing.T) {
	ctx := auth.WithUser(t.Context(), auth.User{Subject: "admin", Roles: []string{"admin"}})
	st := memorystore.New()
	makeService := func(d driver.Driver) *Service {
		reg, err := driver.New(d)
		if err != nil {
			t.Fatal(err)
		}
		if err = reg.Sync(ctx, st); err != nil {
			t.Fatal(err)
		}
		return NewWithDrivers(st, nil, reg)
	}
	svc := makeService(failingDriver{})
	c, err := svc.CreateCourse(ctx, course.CreateCourseInput{Code: "CS1", Term: "Spring", Title: "Lab", AddDropDeadline: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	st.SeedStudent(1, "alice", "Alice")
	alice := auth.WithUser(ctx, auth.User{Subject: "alice", Roles: []string{"student"}})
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
	set, err := svc.CreateResourceSet(ctx, c.ID, "", 1, 0, resource.OwnerTypeTeam, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.AllocateResource(alice, set.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.ProcessResource(ctx, r.ID); !errors.Is(err, resource.ErrProvision) {
		t.Fatal(err)
	}
	if err = svc.RemoveResourceSet(ctx, c.ID, set.ID, resource.Removal{}); err != nil {
		t.Fatal(err)
	}
	if err = svc.ProcessResource(ctx, r.ID); !errors.Is(err, resource.ErrRelease) {
		t.Fatal(err)
	}
	if _, err = svc.AllocateResource(alice, set.ID, nil); !errors.Is(err, resource.ErrSetDeleting) {
		t.Fatal(err)
	}
	if err = svc.DeleteTeam(ctx, team.ID); !errors.Is(err, course.ErrTeamResources) {
		t.Fatal(err)
	}
	svc = makeService(driver.Demo{})
	r, err = st.GetResource(ctx, r.ID)
	if err != nil || r.Phase != resource.Failed || r.NextAttempt == nil {
		t.Fatal(r, err)
	}
	now := time.Now()
	r.NextAttempt = &now
	if err = st.SaveProgress(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err = svc.ProcessResource(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.GetResourceSet(ctx, set.ID); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal("set survived cleanup", err)
	}
	if err = svc.DeleteTeam(ctx, team.ID); err != nil {
		t.Fatal(err)
	}
}
