package memory

import (
	"context"
	"slices"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (r *ResourceStore) hasDependents(id int64) bool {
	for _, item := range r.resources {
		for _, target := range item.Dependencies {
			if target == id {
				return true
			}
		}
	}
	return false
}

func (s *Store) RequestDeletion(ctx context.Context, id, studentID int64, cascade bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	item, ok := r.resources[id]
	if !ok {
		return resource.ErrNotFound
	}
	if studentID != 0 {
		set := r.sets[item.ResourceSetID]
		if _, ok := s.enrollments[set.CourseID][studentID]; !ok || cascade || !set.OwnerType.Supported() {
			return course.ErrForbidden
		}
		if set.OwnerType != resource.OwnerTypeTeam && item.OwnerID != studentID {
			return course.ErrForbidden
		}
		if set.OwnerType != resource.OwnerTypeStudent {
			tid := item.TeamID
			if set.OwnerType == resource.OwnerTypeTeam {
				tid = item.OwnerID
			}
			team := s.teams[tid]
			if team.CourseID != set.CourseID || team.Status != course.Finalized || !slices.Contains(team.Members, studentID) {
				return course.ErrForbidden
			}
		}
	}
	if !cascade && r.hasDependents(id) {
		return resource.ErrDependents
	}
	children := map[int64][]int64{}
	if cascade {
		for child, item := range r.resources {
			for _, parent := range item.Dependencies {
				children[parent] = append(children[parent], child)
			}
		}
	}
	now := time.Now()
	queue := []int64{id}
	seen := map[int64]bool{}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if seen[next] {
			continue
		}
		seen[next] = true
		r.resources[next] = requestRemoval(r.resources[next], now)
		queue = append(queue, children[next]...)
	}
	return nil
}
func requestRemoval(item resource.Resource, now time.Time) resource.Resource {
	if item.DesiredState != resource.Absent {
		item.DesiredState = resource.Absent
		item.Phase = resource.Deleting
		item.NextAttempt = &now
		item.Generation++
		item.LastUpdated = now
	}
	return item
}
func (s *Store) DueResources(ctx context.Context, now time.Time) ([]resource.Resource, error) {
	r := s.resources
	r.mu.RLock()
	defer r.mu.RUnlock()
	first := map[int64]resource.Resource{}
	for _, item := range r.resources {
		if item.NextAttempt == nil || item.NextAttempt.After(now) || item.DesiredState == resource.Absent && r.hasDependents(item.ID) {
			continue
		}
		pid := r.sets[item.ResourceSetID].ProvisionerID
		if prev, ok := first[pid]; !ok || item.NextAttempt.Before(*prev.NextAttempt) {
			first[pid] = item
		}
	}
	var out []resource.Resource
	for _, item := range first {
		out = append(out, item)
	}
	return out, ctx.Err()
}
func (s *Store) WithProvisioner(ctx context.Context, id int64, fn func() error) error {
	if _, busy := s.busy.LoadOrStore(id, true); busy {
		return nil
	}
	defer s.busy.Delete(id)
	return fn()
}
func (s *Store) SaveProgress(ctx context.Context, item resource.Resource) error {
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, ok := r.resources[item.ID]
	if !ok {
		return resource.ErrNotFound
	}
	if prev.Generation == item.Generation {
		prev.Phase = item.Phase
		prev.NextAttempt = item.NextAttempt
	}
	prev.Status = item.Status
	prev.SecretsCiphertext = item.SecretsCiphertext
	prev.LastUpdated = time.Now()
	r.resources[item.ID] = prev
	return ctx.Err()
}

func (s *Store) ExpireGrants(ctx context.Context, now time.Time) error {
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for id, item := range r.resources {
		if r.sets[item.ResourceSetID].ExpiredAt(now) && item.DesiredState == resource.Present {
			r.resources[id] = requestRemoval(item, now)
		}
	}
	return nil
}

func (s *Store) RequestGrantReleases(ctx context.Context, cid int64, expected resource.ReleasePlan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := s.courses[cid]; !ok {
		return course.ErrNotFound
	}
	var ids []int64
	for id, item := range r.resources {
		set := r.sets[item.ResourceSetID]
		if set.CourseID == cid && set.OwnerType.Supported() && item.DesiredState == resource.Present {
			ids = append(ids, id)
		}
	}
	if resource.ReleaseSnapshot(cid, ids) != expected {
		return resource.ErrGrantsChanged
	}
	now := time.Now()
	for _, id := range ids {
		r.resources[id] = requestRemoval(r.resources[id], now)
	}
	return nil
}
