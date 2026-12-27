package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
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
	if set.OwnerType == resource.OwnerTypeTeam {
		teams, err := s.store.StudentTeamIDs(ctx, set.CourseID, id)
		if err != nil {
			return resource.Resource{}, err
		}
		if len(teams) != 1 {
			return resource.Resource{}, course.ErrForbidden
		}
		if err := s.requireEnrollment(ctx, set.CourseID, id); err != nil {
			return resource.Resource{}, err
		}
		id = teams[0]
	} else if set.OwnerType != resource.OwnerTypeStudent {
		return resource.Resource{}, course.ErrForbidden
	}
	return s.createOwnedResource(ctx, set, id, spec)
}

func (s *Service) AllocateResourceForOwner(ctx context.Context, resourceSetID int64, ownerID int64, spec map[string]interface{}) (resource.Resource, error) {
	set, err := s.managedSet(ctx, resourceSetID)
	if err != nil {
		return resource.Resource{}, err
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
	case resource.OwnerTypeTeam:
		team, err := s.store.GetTeam(ctx, ownerID)
		if err != nil {
			return resource.Resource{}, err
		}
		if team.CourseID != set.CourseID {
			return resource.Resource{}, course.ErrForbidden
		}
	case resource.OwnerTypeStudent:
		if err := s.requireEnrollment(ctx, set.CourseID, ownerID); err != nil {
			return resource.Resource{}, err
		}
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
	r, err := s.store.GetResource(ctx, resourceID)
	if err != nil {
		return err
	}
	if _, err := s.managedSet(ctx, r.ResourceSetID); err != nil {
		return err
	}
	return s.store.DeleteResource(ctx, resourceID)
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
		return kind == resource.OwnerTypeStudent && ownerID == studentID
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
		return kind == resource.OwnerTypeStudent && ownerID == id ||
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

func (s *Service) CreateResourceSet(ctx context.Context, courseID int64, rcID int64, ownerType resource.ResourceOwnerType, spec map[string]interface{}) (resource.ResourceSet, error) {
	if err := s.requireCourseManager(ctx, courseID); err != nil {
		return resource.ResourceSet{}, err
	}
	specRaw, err := marshalSpec(spec)
	if err != nil {
		return resource.ResourceSet{}, err
	}
	rs := resource.ResourceSet{
		CourseID:        courseID,
		ResourceClassID: rcID,
		OwnerType:       ownerType,
		Spec:            specRaw,
		Status:          json.RawMessage(`{}`),
	}
	return s.store.CreateResourceSet(ctx, rs)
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
	return s.store.ListResourceClasses(ctx)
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
