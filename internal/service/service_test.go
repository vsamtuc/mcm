package service

import (
	"context"
	"errors"
	"testing"
	"time"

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

func (s *stubStore) UpdateResourceSet(ctx context.Context, rs resource.ResourceSet) error {
	return nil
}

func (s *stubStore) DeleteResourceSet(ctx context.Context, id int64) error {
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
	team, err := svc.CreateTeam(primary, course.CreateTeamInput{CourseID: c.ID, Name: "Alpha"})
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
			_, err = svc.UpdateTeam(ctx, team.ID, course.UpdateTeamInput{Name: &title})
			if !errors.Is(err, tc.want) {
				t.Fatalf("team: %v", err)
			}
		})
	}
	if _, err := svc.UpdateCourse(context.Background(), c.ID, course.UpdateCourseInput{}); !errors.Is(err, course.ErrUnauthenticated) {
		t.Fatal(err)
	}
}

func TestResourceOwnerScope(t *testing.T) {
	st := memorystore.New()
	svc := New(st)
	ctx := auth.WithUser(context.Background(), auth.User{Roles: []string{"admin"}})
	c, err := svc.CreateCourse(ctx, course.CreateCourseInput{AddDropDeadline: time.Now().Add(time.Hour), Code: "CS1", Title: "Intro", Term: "Fall"})
	if err != nil {
		t.Fatal(err)
	}
	team, err := svc.CreateTeam(ctx, course.CreateTeamInput{CourseID: c.ID, Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	st.SeedStudent(team.ID, "student", "Alex")
	student := auth.WithUser(context.Background(), auth.User{Subject: "student", Roles: []string{"student"}})
	class, err := st.CreateResourceClass(ctx, resource.ResourceClass{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	personal, err := svc.CreateResourceSet(ctx, c.ID, class.ID, resource.OwnerTypeStudent, nil)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := svc.CreateResourceSet(ctx, c.ID, class.ID, resource.OwnerTypeTeam, nil)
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
	if err = svc.SetMyEnrollment(peer, c.ID, true); err != nil {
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
	if _, err := svc.TeamAddMember(ctx, team.ID, team.ID); err != nil {
		t.Fatal(err)
	}
	list, err = svc.ListCourseResources(student, c.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("member: %v %v", list, err)
	}
	if _, err := svc.GetResource(student, theirs.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseResource(student, theirs.ID); !errors.Is(err, course.ErrForbidden) {
		t.Fatalf("release: %v", err)
	}
}

func (s *stubStore) StudentTeamIDs(ctx context.Context, courseID, studentID int64) ([]int64, error) {
	return nil, nil
}

func (s *stubStore) EnsureProfessor(context.Context, string, string) error { return nil }
func (s *stubStore) EnsureStudent(context.Context, string, string) error   { return nil }

func (*stubStore) SetSelfEnrollment(context.Context, int64, int64, bool) error {
	panic("unexpected enrollment")
}
func (*stubStore) CourseRoster(context.Context, int64) ([]course.RosterEntry, error) {
	panic("unexpected roster")
}

func (*stubStore) AcquireTeamResource(context.Context, int64, int64, resource.Resource) (resource.Resource, error) {
	panic("unexpected team allocation")
}
