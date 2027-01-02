package memory

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

func copyTeam(t course.Team) course.Team {
	if t.MinTeamSize != nil {
		v := *t.MinTeamSize
		t.MinTeamSize = &v
	}
	if t.MaxTeamSize != nil {
		v := *t.MaxTeamSize
		t.MaxTeamSize = &v
	}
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
	s.reclaimStudent(cid, sid, 0)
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
	for _, sid := range s.teams[t.ID].Members {
		if !slices.Contains(t.Members, sid) {
			s.reclaimStudent(cid, sid, t.ID)
		}
	}
	s.teams[t.ID] = copyTeam(t)
	return t, nil
}

func (s *Store) AcquireGrant(ctx context.Context, cid, sid, tid int64, r resource.Resource, build store.BuildGrantSpec) (resource.Resource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set, err := s.resources.GetResourceSet(ctx, r.ResourceSetID)
	_, enrolled := s.enrollments[cid][sid]
	if err != nil || set.CourseID != cid || !set.OwnerType.Supported() || !enrolled {
		return resource.Resource{}, course.ErrForbidden
	}
	var t course.Team
	if set.OwnerType != resource.OwnerTypeStudent {
		t = s.teams[tid]
		if t.CourseID != cid || !slices.Contains(t.Members, sid) {
			return resource.Resource{}, course.ErrForbidden
		}
		if t.Status != course.Finalized {
			return resource.Resource{}, course.ErrFinalizedOnly
		}
	}
	r.OwnerID, r.TeamID = set.OwnerType.Scope(sid, t.ID)
	if !s.courses[cid].Active {
		return resource.Resource{}, resource.ErrCourseInactive
	}
	if set.ExpiredAt(time.Now()) {
		return resource.Resource{}, resource.ErrExpired
	}
	if set.Deleting {
		return resource.Resource{}, resource.ErrSetDeleting
	}
	limit, err := set.OwnerLimit()
	if err != nil {
		return resource.Resource{}, err
	}
	items, err := s.resources.ListResourcesBySet(ctx, set.ID)
	if err != nil {
		return resource.Resource{}, err
	}
	for _, item := range items {
		if item.OwnerID == r.OwnerID && item.TeamID == r.TeamID {
			limit--
		}
	}
	if limit <= 0 {
		return resource.Resource{}, resource.ErrLimit
	}
	rs := s.resources
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if live, ok := rs.sets[set.ID]; !ok || live.Deleting {
		return resource.Resource{}, resource.ErrSetDeleting
	}
	taken := make(map[string]bool)
	var candidates []resource.Resource
	for _, item := range rs.resources {
		target := rs.sets[item.ResourceSetID]
		if target.ResourceClassID == set.ResourceClassID {
			var spec struct{ Name string }
			if json.Unmarshal(item.Spec, &spec) == nil && spec.Name != "" {
				taken[spec.Name] = true
			}
		}
		owner, team := target.OwnerType.Scope(sid, t.ID)
		if !target.Deleting && target.CourseID == cid && item.OwnerID == owner && item.TeamID == team {
			candidates = append(candidates, item)
		}
	}
	ids, deps, err := resource.Resolve(set.Dependencies, candidates)
	if err != nil {
		return resource.Resource{}, err
	}
	r.Dependencies = ids
	if build != nil {
		r.ID = rs.nextResourceID
		rs.nextResourceID++
		info := resource.TeamInfo{ID: t.ID, Name: t.Name}
		for _, memberID := range t.Members {
			st, ok := s.students[memberID]
			if !ok {
				return resource.Resource{}, course.ErrNotFound
			}
			info.Members = append(info.Members, resource.StudentInfo{ID: memberID, Username: st.FullName})
		}
		slices.SortFunc(info.Members, func(a, b resource.StudentInfo) int { return cmp.Compare(a.ID, b.ID) })
		r.Spec, err = build(
			r.ID, s.courses[cid], info,
			resource.StudentInfo{ID: sid, Username: s.students[sid].FullName},
			deps, taken,
		)
		if err != nil {
			return resource.Resource{}, err
		}
	}
	return rs.createResource(r)
}

func (s *Store) checkTeamRelease(ctx context.Context, cid, tid int64) error {
	sets, err := s.resources.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return err
	}
	for _, set := range sets {

		items, err := s.resources.ListResourcesBySet(ctx, set.ID)
		if err != nil {
			return err
		}
		for _, item := range items {
			if tid == 0 || set.OwnerType == resource.OwnerTypeTeam && item.OwnerID == tid || item.TeamID == tid {
				return course.ErrTeamResources
			}
		}
	}
	return nil
}

func (s *Store) reclaimStudent(cid, sid, tid int64) {
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, item := range r.resources {
		set := r.sets[item.ResourceSetID]
		if set.CourseID == cid && item.OwnerID == sid && ((tid == 0 && set.OwnerType == resource.OwnerTypeStudent) || (set.OwnerType == resource.OwnerTypeStudentInTeam && (tid == 0 || item.TeamID == tid))) {
			r.resources[id] = requestRemoval(item, time.Now())
		}
	}
}
