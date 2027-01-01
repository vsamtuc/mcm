package store

import (
	"context"
	"encoding/json"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// Store abstracts persistence for all domain entities.
type Store interface {
	EnsureProfessor(ctx context.Context, subject, username string) error
	EnsureStudent(ctx context.Context, subject, username string) error

	ListCourses(ctx context.Context) ([]course.Course, error)
	GetCourse(ctx context.Context, id int64) (course.Course, error)
	ImportCourse(ctx context.Context, input course.CreateCourseInput, active bool, sets []resource.ResourceSet) (course.Course, error)
	CreateCourse(ctx context.Context, input course.CreateCourseInput) (course.Course, error)
	UpdateCourse(ctx context.Context, id int64, input course.UpdateCourseInput) (course.Course, error)
	DeleteCourse(ctx context.Context, id int64) error
	UpdateCourseActive(ctx context.Context, id int64, active bool) (course.Course, error)

	ListProfessors(ctx context.Context) ([]course.Professor, error)
	ProfessorCourses(ctx context.Context, professorID int64) ([]course.Course, error)

	// FindProfessorIDBySubject returns the professor ID associated with
	// the given subject (keycloak ID).
	FindProfessorIDBySubject(ctx context.Context, subject string) (int64, error)

	FindStudentIDBySubject(ctx context.Context, subject string) (int64, error)
	ListStudents(ctx context.Context) ([]course.Student, error)
	EnrollmentPassword(ctx context.Context, courseID int64) (string, error)
	SetEnrollmentPassword(ctx context.Context, courseID int64, password string) error
	SetSelfEnrollment(ctx context.Context, courseID, studentID int64, enrolled bool, password string) error
	CourseRoster(ctx context.Context, courseID int64) ([]course.RosterEntry, error)
	StudentCourses(ctx context.Context, studentID int64) ([]course.Course, error)
	EnrollStudent(ctx context.Context, courseID int64, studentID int64) error
	UnenrollStudent(ctx context.Context, courseID int64, studentID int64) error

	StudentTeamIDs(ctx context.Context, courseID, studentID int64) ([]int64, error)
	GetTeam(ctx context.Context, teamID int64) (course.Team, error)
	ListTeams(ctx context.Context, courseID int64) ([]course.Team, error)
	ApplyTeamChange(ctx context.Context, courseID, actor int64, change course.TeamChange) (course.Team, error)

	AcquireGrant(ctx context.Context, cid, sid, tid int64, r resource.Resource, build BuildGrantSpec) (resource.Resource, error)
	resource.Store
	resource.WorkStore
}

// BuildGrantSpec runs after authorization and quota checks under the course
// lock. It must not perform I/O or call the store.
type BuildGrantSpec func(
	int64,
	course.Course,
	resource.TeamInfo,
	resource.StudentInfo,
	map[string]resource.Resource,
	map[string]bool,
) (json.RawMessage, error)

// InsertSets translates the plan's one-based local IDs into persisted IDs.
// Callers hold a transaction or an exclusive lock for the entire course.
func InsertSets(courseID int64, sets []resource.ResourceSet, insert func(resource.ResourceSet) (resource.ResourceSet, error)) error {
	ids := map[int64]int64{}
	for _, set := range sets {
		set.CourseID = courseID
		local := set.ID
		set.ID = 0
		bindings := resource.Bindings{}
		for name, dep := range set.Dependencies {
			if ids[dep] == 0 {
				return resource.ErrDependency
			}
			bindings[name] = ids[dep]
		}
		set.Dependencies = bindings
		created, err := insert(set)
		if err != nil {
			return err
		}
		ids[local] = created.ID
	}
	return nil
}
