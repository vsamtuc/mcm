package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func copyTeam(t course.Team) course.Team {
	t.Ready = slices.Clone(t.Ready)
	t.Members = slices.Clone(t.Members)
	t.Invitations = slices.Clone(t.Invitations)
	return t
}

func (s *Store) GetTeam(ctx context.Context, id int64) (course.Team, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.teams[id]
	if !ok {
		return course.Team{}, course.ErrTeamMissing
	}
	return copyTeam(t), ctx.Err()
}

func (s *Store) teamsLocked(cid int64) []course.Team {
	teams := make([]course.Team, 0)
	for _, t := range s.teams {
		if t.CourseID == cid {
			teams = append(teams, copyTeam(t))
		}
	}
	slices.SortFunc(teams, func(a, b course.Team) int { return cmp.Compare(a.ID, b.ID) })
	return teams
}

func (s *Store) ListTeams(ctx context.Context, cid int64) ([]course.Team, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.teamsLocked(cid), ctx.Err()
}

func without(ids []int64, id int64) []int64 {
	return slices.DeleteFunc(ids, func(n int64) bool { return n == id })
}

func (s *Store) dropTeamLocked(cid, sid int64, self bool) error {
	for _, t := range s.teams {
		if t.CourseID == cid && t.Status != course.Disbanded && slices.Contains(t.Members, sid) {
			if err := t.CanWithdraw(s.courses[cid], self); err != nil {
				return err
			}
		}
	}
	for id, t := range s.teams {
		if t.CourseID != cid || t.Status == course.Disbanded {
			continue
		}
		if slices.Contains(t.Members, sid) {
			t.ResetConsent()
			t.Members = without(t.Members, sid)
		}
		t.Invitations = without(t.Invitations, sid)
		if len(t.Members) == 0 {
			t.Invitations = nil
		}
		s.teams[id] = t
	}
	return nil
}

func (s *Store) ApplyTeamChange(ctx context.Context, cid, actor int64, m course.TeamChange) (course.Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return course.Team{}, err
	}
	c, ok := s.courses[cid]
	if !ok {
		return course.Team{}, course.ErrNotFound
	}
	enrolled := map[int64]bool{}
	for _, id := range []int64{actor, m.StudentID, m.ReplacementID} {
		_, enrolled[id] = s.enrollments[cid][id]
	}
	t, err := m.Transition(c, s.teamsLocked(cid), actor, enrolled, time.Now())
	if err != nil {
		return course.Team{}, err
	}
	if t.Status == course.Disbanded {
		if err := s.checkTeamRelease(ctx, cid, t.ID); err != nil {
			return course.Team{}, err
		}
	}
	if t.ID == 0 {
		t.ID = s.nextTeamID
		s.nextTeamID++
	}
	for _, sid := range t.Members {
		if slices.Contains(s.teams[t.ID].Members, sid) {
			continue
		}
		for id, other := range s.teams {
			if other.CourseID == cid && id != t.ID {
				other.Invitations = without(other.Invitations, sid)
				s.teams[id] = other
			}
		}
	}
	s.teams[t.ID] = t
	return copyTeam(t), nil
}

func (s *Store) AcquireTeamResource(ctx context.Context, cid, sid int64, r resource.Resource) (resource.Resource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.teams[r.OwnerID]
	_, enrolled := s.enrollments[cid][sid]
	if !ok || t.CourseID != cid || !enrolled || !slices.Contains(t.Members, sid) {
		return resource.Resource{}, course.ErrForbidden
	}
	if t.Status != course.Finalized {
		return resource.Resource{}, course.ErrFinalizedOnly
	}
	set, err := s.resources.GetResourceSet(ctx, r.ResourceSetID)
	if err != nil || set.CourseID != cid || set.OwnerType != resource.OwnerTypeTeam {
		return resource.Resource{}, course.ErrForbidden
	}
	return s.resources.CreateResource(ctx, r)
}

func (s *Store) checkTeamRelease(ctx context.Context, cid, tid int64) error {
	sets, err := s.resources.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return err
	}
	for _, set := range sets {
		if set.OwnerType != resource.OwnerTypeTeam {
			continue
		}
		items, err := s.resources.ListResourcesBySet(ctx, set.ID)
		if err != nil {
			return err
		}
		for _, item := range items {
			if tid == 0 || item.OwnerID == tid {
				return course.ErrTeamResources
			}
		}
	}
	return nil
}
