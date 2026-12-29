package service

import (
	"context"
	"slices"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Service) acquireTeam(ctx context.Context, cid, tid, sid, setID int64, spec map[string]interface{}) (resource.Resource, error) {
	if sid <= 0 {
		return resource.Resource{}, course.ErrForbidden
	}
	raw, err := marshalSpec(spec)
	if err != nil {
		return resource.Resource{}, err
	}
	return s.store.AcquireTeamResource(ctx, cid, sid, resource.Resource{ResourceSetID: setID, OwnerID: tid, Spec: raw})
}

func (s *Service) teamResources(ctx context.Context, cid int64, teams []course.Team) error {
	if !slices.ContainsFunc(teams, func(t course.Team) bool { return t.Status == course.Finalized }) {
		return nil
	}
	sets, err := s.store.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return err
	}
	for _, set := range sets {
		if set.OwnerType != resource.OwnerTypeTeam {
			continue
		}
		class, err := s.store.GetResourceClass(ctx, set.ResourceClassID)
		if err != nil {
			return err
		}
		items, err := s.store.ListResourcesBySet(ctx, set.ID)
		if err != nil {
			return err
		}
		ids := map[int64][]int64{}
		for _, r := range items {
			ids[r.OwnerID] = append(ids[r.OwnerID], r.ID)
		}
		for i, t := range teams {
			if t.Status == course.Finalized {
				teams[i].Resources = append(t.Resources, course.TeamResource{SetID: set.ID, Name: class.Name, IDs: ids[t.ID]})
			}
		}
	}
	return nil
}

func (s *Service) changeTeamResource(ctx context.Context, cid, actor int64, m course.TeamChange) (course.Team, error) {
	if m.Action == "acquire" {
		if _, err := s.acquireTeam(ctx, cid, m.TeamID, actor, m.SetID, nil); err != nil {
			return course.Team{}, err
		}
	} else {
		if actor != 0 {
			return course.Team{}, course.ErrForbidden
		}
		r, err := s.store.GetResource(ctx, m.ResourceID)
		if err != nil {
			return course.Team{}, err
		}
		set, err := s.store.GetResourceSet(ctx, r.ResourceSetID)
		if err != nil {
			return course.Team{}, err
		}
		if m.TeamID <= 0 || r.OwnerID != m.TeamID || set.CourseID != cid || set.OwnerType != resource.OwnerTypeTeam {
			return course.Team{}, course.ErrForbidden
		}
		if err = s.ReleaseResource(ctx, r.ID); err != nil {
			return course.Team{}, err
		}
	}
	teams, err := s.ListTeams(ctx, cid)
	if err != nil {
		return course.Team{}, err
	}
	for _, t := range teams {
		if t.ID == m.TeamID {
			return t, nil
		}
	}
	return course.Team{}, course.ErrTeamMissing
}
