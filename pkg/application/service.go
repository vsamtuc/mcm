package application

import (
	"context"
	"encoding/json"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// Service exposes the application use cases to the transport layer.
type Service interface {
	ImportCourse(context.Context, CourseSpec) (course.Course, error)
	ExportCourse(context.Context, string) (CourseManifest, error)
	ExportProvisioner(context.Context, string) (ProvisionerManifest, error)
	CourseDirectory(ctx context.Context, courseID int64) (course.Directory, error)
	TeamPage(ctx context.Context, courseID int64) ([]course.Team, course.Usernames, []course.RosterEntry, error)
	ChangeTeamByUsername(ctx context.Context, courseID int64, change course.TeamChange, username string) (course.Team, error)
	LookupUser(ctx context.Context, username string) (DirectoryUser, error)
	SetUserRole(ctx context.Context, id, role string, grant bool) error

	// EnsureProfile links the authenticated subject to its academic profile.
	EnsureProfile(ctx context.Context) error
	MyAcademicID(ctx context.Context) (int64, error)

	// Manage users
	ListProfessors(ctx context.Context) ([]course.Professor, error)
	ProfessorCourses(ctx context.Context, professorID int64) ([]course.Course, error)

	// Course management
	ListCourses(ctx context.Context) ([]course.Course, error)
	GetCourse(ctx context.Context, id int64) (course.Course, error)
	SetCourseActive(ctx context.Context, id int64) (course.Course, error)
	SetCourseInactive(ctx context.Context, id int64) (course.Course, error)
	CreateCourse(ctx context.Context, input course.CreateCourseInput) (course.Course, error)
	UpdateCourse(ctx context.Context, id int64, input course.UpdateCourseInput) (course.Course, error)
	DeleteCourse(ctx context.Context, id int64) error

	// Course instructor management
	AddCourseInstructor(ctx context.Context, courseID int64, instructor course.Instructor) (course.Course, error)
	RemoveCourseInstructor(ctx context.Context, courseID int64, professorID int64) (course.Course, error)

	// Students
	ListStudents(ctx context.Context) ([]course.Student, error)
	ManagedCourses(ctx context.Context) ([]course.Course, error)
	MyCourses(ctx context.Context) ([]course.Course, error)
	EnrollmentPassword(ctx context.Context, courseID int64) (string, error)
	SetEnrollmentPassword(ctx context.Context, courseID int64, password string) error
	SetMyEnrollment(ctx context.Context, courseID int64, enrolled bool, password string) error
	CourseRoster(ctx context.Context, courseID int64) ([]course.RosterEntry, error)
	StudentCourses(ctx context.Context, studentID int64) ([]course.Course, error)
	EnrollStudentInCourse(ctx context.Context, courseID int64, studentID int64) (course.Course, error)
	UnenrollStudentFromCourse(ctx context.Context, courseID int64, studentID int64) (course.Course, error)

	// Teams
	ChangeTeam(ctx context.Context, courseID int64, change course.TeamChange) (course.Team, error)
	ListTeamInvitations(ctx context.Context, courseID, teamID int64, incoming bool) ([]course.TeamInvitation, error)
	ListTeams(ctx context.Context, courseID int64) ([]course.Team, error)
	CreateTeam(ctx context.Context, input course.CreateTeamInput) (course.Team, error)
	UpdateTeam(ctx context.Context, teamID int64, input course.UpdateTeamInput) (course.Team, error)
	DeleteTeam(ctx context.Context, teamID int64) error

	TeamAddMember(ctx context.Context, teamID int64, studentID int64) (course.Team, error)
	TeamRemoveMember(ctx context.Context, teamID int64, studentID int64) (course.Team, error)

	/*
	   Resource management, generic API.

	   This part of the API manages resource sets and resources in a resource-agnostic way.
	   In-process drivers will handle provider-specific provisioning and cleanup.
	*/

	// Resource allocation and release. The AllocateResource() call allocates a resource
	// from the given ResourceSet, with the given spec. The owner of the resource is extracted
	// from the caller, which must be a student. If the resource set allocates team resources,
	// the student must be enrolled and a member of a finalized team.
	AllocateResource(ctx context.Context,
		resourceSetID int64,
		spec map[string]interface{}) (resource.Resource, error)

	// This call allocates a resource for a specific owner (course or student).
	// The ownerID field is interpreted based on the ResourceSet's OwnerType.
	// This is useful for instructors or admins who want to allocate resources on behalf of others.
	AllocateResourceForOwner(ctx context.Context,
		resourceSetID int64,
		ownerID int64,
		spec map[string]interface{}) (resource.Resource, error)

	ReleaseResource(ctx context.Context, resourceID int64) error

	// Get a resource by ID. The resource can be owned by a course, student or team.
	// The caller must have access to the resource, either as a student owning it, as a member
	// of the team owning it, or as an instructor of the course.
	GetResource(ctx context.Context, id int64) (resource.Resource, error)

	// List the resources owned by a particular student. Only current enrollments are included.
	ListResourcesByStudent(ctx context.Context, studentID int64) ([]resource.Resource, error)

	// List the resources owned by a particular team. Caller must be an instructor of the
	// course the team belongs to, or a student member of the team.
	ListResourcesByTeam(ctx context.Context, teamID int64) ([]resource.Resource, error)

	// ListCourseResources returns resources visible to the caller.
	// Managers see all resources. Enrolled students see their own and resources shared with their teams.
	ListCourseResources(ctx context.Context, courseID int64) ([]resource.Resource, error)

	// List the resources associated with a particular resource set. Caller must be an
	// instructor of the course the resource set belongs to.
	ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error)

	/*
		Resource set management
	*/
	ProvisionerTypes(ctx context.Context) ([]resource.ProvisionerType, error)
	ListProvisioners(ctx context.Context) ([]resource.ProvisionerInfo, error)
	CourseProvisioners(ctx context.Context, cid, classID int64) ([]resource.ProvisionerInfo, error)
	Provisioner(ctx context.Context, id int64) (resource.ProvisionerDetail, error)
	CreateProvisioner(ctx context.Context, in resource.ProvisionerInput) (resource.ProvisionerInfo, error)
	UpdateProvisioner(ctx context.Context, id int64, in resource.ProvisionerInput) error
	DeleteProvisioner(ctx context.Context, id int64) error
	CheckProvisioner(ctx context.Context, id int64) error

	// Create a ResourceSet for the given course and resource class.
	CreateResourceSet(ctx context.Context,
		courseID int64, name string, rcID, provisionerID int64, ownerType resource.ResourceOwnerType,
		spec map[string]interface{}, dependencies resource.Bindings, expiresAt *time.Time) (resource.ResourceSet, error)

	AcquireGrant(ctx context.Context, cid, setID int64) (resource.Grant, error)
	AcquireGrantForStudent(ctx context.Context, cid, setID int64, username string) (resource.Grant, error)
	Grants(ctx context.Context, cid int64) ([]resource.Grant, error)
	GrantSecrets(ctx context.Context, cid, id int64) (json.RawMessage, error)
	ReleaseGrant(ctx context.Context, cid, id int64, cascade bool) error
	PreviewGrantReleases(ctx context.Context, cid int64) (resource.ReleasePlan, error)
	ReleaseAllGrants(ctx context.Context, cid int64, expected resource.ReleasePlan) error

	// RemoveResourceSet schedules cleanup of all grants. A non-nil count must match at confirmation.
	RenameResourceSet(ctx context.Context, courseID, id int64, name string) error
	RemoveResourceSet(ctx context.Context, courseID, setID int64, opts resource.Removal) error

	// Return all resource sets associated with a given course. Caller must be
	// an instructor of the course, or a student enrolled in the course (or an admin).
	ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error)

	// Return all resource sets associated with a given resource class. Caller must be an
	// admin.
	ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error)

	/*
		Resource class lifecycle management

		Resource classes are defined by the corresponding resource driver operations
		during initialization. Therefore, we only expose listing as an API operation.
	*/
	ResourceSchemas(ctx context.Context, classID int64) (resource.Schemas, error)
	ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error)
}
