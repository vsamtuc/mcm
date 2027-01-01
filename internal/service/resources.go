package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/naming"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Service) AllocateResource(ctx context.Context, resourceSetID int64, spec map[string]interface{}) (resource.Resource, error) {
	id, err := s.currentStudent(ctx)
	if err != nil {
		return resource.Resource{}, err
	}
	set, err := s.store.GetResourceSet(ctx, resourceSetID)
	if err != nil {
		return resource.Resource{}, err
	}
	return s.allocateForStudent(ctx, set, id, spec)
}

// The selected student's current enrollment and membership determine the
// owner. The store verifies both again when committing the grant.
func (s *Service) allocateForStudent(ctx context.Context, set resource.ResourceSet, id int64, spec map[string]interface{}) (resource.Resource, error) {
	if set.OwnerType == resource.OwnerTypeTeam || set.OwnerType == resource.OwnerTypeStudentInTeam {
		teams, err := s.store.StudentTeamIDs(ctx, set.CourseID, id)
		if err != nil {
			return resource.Resource{}, err
		}
		if len(teams) != 1 {
			return resource.Resource{}, course.ErrFinalizedOnly
		}
		if err := s.requireEnrollment(ctx, set.CourseID, id); err != nil {
			return resource.Resource{}, err
		}
		return s.acquireGrant(ctx, set.CourseID, teams[0], id, set.ID, spec)
	} else if set.OwnerType != resource.OwnerTypeStudent {
		return resource.Resource{}, course.ErrForbidden
	}
	return s.acquireGrant(ctx, set.CourseID, 0, id, set.ID, spec)
}

func (s *Service) AllocateResourceForOwner(ctx context.Context, resourceSetID int64, ownerID int64, spec map[string]interface{}) (resource.Resource, error) {
	set, err := s.managedSet(ctx, resourceSetID)
	if err != nil {
		return resource.Resource{}, err
	}
	if set.OwnerType == resource.OwnerTypeStudent {
		return s.acquireGrant(ctx, set.CourseID, 0, ownerID, set.ID, spec)
	}
	return s.createOwnedResource(ctx, set, ownerID, spec)
}

func (s *Service) createOwnedResource(ctx context.Context, set resource.ResourceSet, ownerID int64, spec map[string]interface{}) (resource.Resource, error) {
	if ownerID <= 0 {
		return resource.Resource{}, fmt.Errorf("owner_id must be positive")
	}
	switch set.OwnerType {
	case resource.OwnerTypeCourse:
		if ownerID != set.CourseID {
			return resource.Resource{}, course.ErrForbidden
		}
	case resource.OwnerTypeTeam, resource.OwnerTypeStudentInTeam, resource.OwnerTypeStudent:
		// Driver-backed grants require an enrolled student, never a raw team ID.
		return resource.Resource{}, course.ErrForbidden
	default:
		return resource.Resource{}, fmt.Errorf("unsupported owner type %q", set.OwnerType)
	}
	specRaw, err := marshalSpec(spec)
	if err != nil {
		return resource.Resource{}, err
	}
	res := resource.Resource{
		ResourceSetID: set.ID,
		OwnerID:       ownerID,
		Spec:          specRaw,
		Status:        json.RawMessage(`{}`),
	}
	return s.store.CreateResource(ctx, res)
}

func (s *Service) ReleaseResource(ctx context.Context, resourceID int64) error {
	item, err := s.store.GetResource(ctx, resourceID)
	if err != nil {
		return err
	}
	set, err := s.store.GetResourceSet(ctx, item.ResourceSetID)
	if err != nil {
		return err
	}
	if !set.OwnerType.Supported() {
		if err = s.requireCourseManager(ctx, set.CourseID); err != nil {
			return err
		}
		return s.store.DeleteResource(ctx, resourceID)
	}
	actor, err := s.teamActor(ctx, set.CourseID)
	if err != nil {
		return err
	}
	return s.requestRelease(ctx, resourceID, actor, false)
}

// actor is the authenticated student ID or zero for a verified manager.
// The store rechecks student ownership under the same lock as deletion.
func (s *Service) requestRelease(ctx context.Context, id, actor int64, cascade bool) error {
	if actor != 0 && cascade {
		return course.ErrForbidden
	}
	if err := s.store.RequestDeletion(ctx, id, actor, cascade); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Service) GetResource(ctx context.Context, id int64) (resource.Resource, error) {
	r, err := s.store.GetResource(ctx, id)
	if err != nil {
		return resource.Resource{}, err
	}
	set, err := s.store.GetResourceSet(ctx, r.ResourceSetID)
	if err != nil {
		return resource.Resource{}, err
	}
	visible, err := s.resourceVisibility(ctx, set.CourseID)
	if err != nil {
		return resource.Resource{}, err
	}
	if !visible(set.OwnerType, r.OwnerID) {
		return resource.Resource{}, course.ErrForbidden
	}
	return r, nil
}

func (s *Service) ListResourcesByStudent(ctx context.Context, studentID int64) ([]resource.Resource, error) {
	if err := s.requireStudentOrAdmin(ctx, studentID); err != nil {
		return nil, err
	}
	courses, err := s.store.StudentCourses(ctx, studentID)
	if err != nil {
		return nil, err
	}
	var sets []resource.ResourceSet
	for _, c := range courses {
		courseSets, err := s.store.ListResourceSetsByCourse(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		sets = append(sets, courseSets...)
	}
	return s.listResourcesForSets(ctx, sets, func(kind resource.ResourceOwnerType, ownerID int64) bool {
		return (kind == resource.OwnerTypeStudent || kind == resource.OwnerTypeStudentInTeam) && ownerID == studentID
	})
}

func (s *Service) ListResourcesByTeam(ctx context.Context, teamID int64) ([]resource.Resource, error) {
	team, err := s.store.GetTeam(ctx, teamID)
	if err != nil {
		return nil, err
	}
	visible, err := s.resourceVisibility(ctx, team.CourseID)
	if err != nil {
		return nil, err
	}
	if !visible(resource.OwnerTypeTeam, teamID) {
		return nil, course.ErrForbidden
	}
	sets, err := s.store.ListResourceSetsByCourse(ctx, team.CourseID)
	if err != nil {
		return nil, err
	}
	return s.listResourcesForSets(ctx, sets, func(kind resource.ResourceOwnerType, ownerID int64) bool {
		return kind == resource.OwnerTypeTeam && ownerID == teamID
	})
}

func (s *Service) requireEnrollment(ctx context.Context, courseID, studentID int64) error {
	courses, err := s.store.StudentCourses(ctx, studentID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(courses, func(c course.Course) bool { return c.ID == courseID }) {
		return course.ErrForbidden
	}
	return nil
}

type ownerFilter func(resource.ResourceOwnerType, int64) bool

// resourceVisibility limits enrolled students to personal and team resources.
func (s *Service) resourceVisibility(ctx context.Context, courseID int64) (ownerFilter, error) {
	err := s.requireCourseManager(ctx, courseID)
	if err == nil {
		return func(resource.ResourceOwnerType, int64) bool { return true }, nil
	}
	if !errors.Is(err, course.ErrForbidden) {
		return nil, err
	}
	id, err := s.currentStudent(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireEnrollment(ctx, courseID, id); err != nil {
		return nil, err
	}
	teams, err := s.store.StudentTeamIDs(ctx, courseID, id)
	if err != nil {
		return nil, err
	}
	return func(kind resource.ResourceOwnerType, ownerID int64) bool {
		return (kind == resource.OwnerTypeStudent || kind == resource.OwnerTypeStudentInTeam) && ownerID == id ||
			kind == resource.OwnerTypeTeam && slices.Contains(teams, ownerID)
	}, nil
}

func (s *Service) ListCourseResources(ctx context.Context, courseID int64) ([]resource.Resource, error) {
	visible, err := s.resourceVisibility(ctx, courseID)
	if err != nil {
		return nil, err
	}
	sets, err := s.store.ListResourceSetsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	return s.listResourcesForSets(ctx, sets, visible)
}

func (s *Service) ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error) {
	if _, err := s.managedSet(ctx, resourceSetID); err != nil {
		return nil, err
	}
	return s.store.ListResourcesBySet(ctx, resourceSetID)
}

func (s *Service) CreateResourceSet(
	ctx context.Context, courseID int64, name string, rcID, provisionerID int64,
	ownerType resource.ResourceOwnerType, spec map[string]interface{},
	deps resource.Bindings, expiresAt *time.Time,
) (resource.ResourceSet, error) {
	if err := s.requireCourseManager(ctx, courseID); err != nil {
		return resource.ResourceSet{}, err
	}
	if name != "" && !naming.ValidLabel(name) {
		return resource.ResourceSet{}, resource.ErrInvalidSetName
	}
	specRaw, err := marshalSpec(spec)
	if err != nil {
		return resource.ResourceSet{}, err
	}
	rs := resource.ResourceSet{
		Name: name, ProvisionerID: provisionerID,
		CourseID: courseID, ResourceClassID: rcID,
		Dependencies: deps,
		ExpiresAt:    expiresAt,
		OwnerType:    ownerType,
		Spec:         specRaw,
	}
	if err = s.validateSet(ctx, rs, s.store.GetResourceSet); err != nil {
		return resource.ResourceSet{}, err
	}
	return s.store.CreateResourceSet(ctx, rs)
}

func (s *Service) validateSet(ctx context.Context, rs resource.ResourceSet,
	lookup func(context.Context, int64) (resource.ResourceSet, error)) error {
	if !rs.OwnerType.Supported() {
		return resource.ErrDependency
	}
	d, err := s.driverFor(ctx, rs)
	if err != nil {
		return err
	}

	p, err := s.loadProvisioner(ctx, rs.ProvisionerID)
	if err != nil {
		return err
	}
	if err = s.drivers.ValidateSet(ctx, d, rs, p); err != nil {
		return err
	}
	if s.vault == nil && driver.RequiresSecrets(d, rs) {
		return resource.ErrSecretsUnavailable
	}
	for name, id := range rs.Dependencies {
		target, err := lookup(ctx, id)
		if err != nil || target.CourseID != rs.CourseID || target.Deleting || !rs.OwnerType.CanUse(target.OwnerType) {
			return resource.ErrDependency
		}
		limit, err := target.OwnerLimit()
		if err != nil || limit != 1 {
			return resource.ErrAmbiguous
		}
		other, err := s.driverFor(ctx, target)
		if err != nil || !d.Class().Dependencies[name].Matches(other.Class(), rs, target) {
			return resource.ErrDependency
		}
	}
	return nil
}

func (s *Service) RenameResourceSet(ctx context.Context, cid, id int64, name string) error {
	if err := s.requireCourseManager(ctx, cid); err != nil {
		return err
	}
	if !naming.ValidLabel(name) {
		return resource.ErrInvalidSetName
	}
	return s.store.RenameResourceSet(ctx, cid, id, name)
}

// RemoveResourceSet closes the set to acquisitions and schedules all outstanding
// grants for deletion. Only the final confirmed release removes a nonempty set.
func (s *Service) RemoveResourceSet(ctx context.Context, cid, id int64, opts resource.Removal) error {
	if err := s.requireCourseManager(ctx, cid); err != nil {
		return err
	}
	if err := s.store.RemoveResourceSet(ctx, cid, id, opts); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Service) ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error) {
	if _, err := s.resourceVisibility(ctx, courseID); err != nil {
		return nil, err
	}
	return s.store.ListResourceSetsByCourse(ctx, courseID)
}

func (s *Service) ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.store.ListResourceSetsByClass(ctx, resourceClassID)
}

func (s *Service) ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return nil, course.ErrUnauthenticated
	}
	all, err := s.store.ListResourceClasses(ctx)
	if err != nil {
		return all, err
	}
	supported := make([]resource.ResourceClass, 0)
	for _, class := range all {
		if d, ok := s.drivers.Lookup(class); ok {
			class.OwnerTypes = d.Class().OwnerTypes
			class.ProvisionerTypes = nil
			for _, typ := range d.Class().ProvisionerTypes {
				if s.drivers.Provisioners.Available(typ) {
					class.ProvisionerTypes = append(class.ProvisionerTypes, typ)
				}
			}
			class.Dependencies = d.Class().Dependencies
			supported = append(supported, class)
		}
	}
	return supported, nil
}

func (s *Service) managedSet(ctx context.Context, id int64) (resource.ResourceSet, error) {
	set, err := s.store.GetResourceSet(ctx, id)
	if err != nil {
		return resource.ResourceSet{}, err
	}
	if err := s.requireCourseManager(ctx, set.CourseID); err != nil {
		return resource.ResourceSet{}, err
	}
	return set, nil
}

func marshalSpec(spec map[string]interface{}) (json.RawMessage, error) {
	if spec == nil {
		return json.RawMessage(`{}`), nil
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return data, nil
}

func (s *Service) listResourcesForSets(ctx context.Context, sets []resource.ResourceSet, filter ownerFilter) ([]resource.Resource, error) {
	items := make([]resource.Resource, 0)
	for _, rs := range sets {
		resources, err := s.store.ListResourcesBySet(ctx, rs.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range resources {
			if filter(rs.OwnerType, r.OwnerID) {
				items = append(items, r)
			}
		}
	}
	return items, nil
}

func (s *Service) ResourceSchemas(ctx context.Context, id int64) (resource.Schemas, error) {
	if _, ok := auth.UserFrom(ctx); !ok {
		return resource.Schemas{}, course.ErrUnauthenticated
	}
	c, err := s.store.GetResourceClass(ctx, id)
	if err != nil {
		return resource.Schemas{}, err
	}
	d, ok := s.drivers.Lookup(c)
	if !ok {
		return resource.Schemas{}, course.ErrNotFound
	}
	return d.Schemas(), nil
}
