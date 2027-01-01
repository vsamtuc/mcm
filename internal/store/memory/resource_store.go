package memory

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

type ResourceStore struct {
	certificates      map[int64]map[int64]cachedCertificate
	mu                sync.RWMutex
	nextProvisionerID int64
	provisioners      map[int64]resource.ProvisionerRecord
	nextClassID       int64
	nextSetID         int64
	nextResourceID    int64
	classes           map[int64]resource.ResourceClass
	sets              map[int64]resource.ResourceSet
	resources         map[int64]resource.Resource
}

func NewResourceStore() *ResourceStore {
	return &ResourceStore{
		certificates:      make(map[int64]map[int64]cachedCertificate),
		nextProvisionerID: 2, provisioners: map[int64]resource.ProvisionerRecord{
			0: {ID: 0, Name: "Null", Type: resource.NullType, Spec: []byte("{}")},
			1: {ID: 1, Name: "demo", Type: "demo", Spec: []byte("{}")},
		}, nextClassID: 1,
		nextSetID:      1,
		nextResourceID: 1,
		classes:        make(map[int64]resource.ResourceClass),
		sets:           make(map[int64]resource.ResourceSet),
		resources:      make(map[int64]resource.Resource),
	}
}

func (s *ResourceStore) CreateResourceClass(ctx context.Context, rc resource.ResourceClass) (resource.ResourceClass, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rc.ID = s.nextClassID
	s.nextClassID++
	s.classes[rc.ID] = rc
	return rc, nil
}

func (s *ResourceStore) GetResourceClass(ctx context.Context, id int64) (resource.ResourceClass, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rc, ok := s.classes[id]
	if !ok {
		return resource.ResourceClass{}, resource.ErrNotFound
	}
	return rc, nil
}

func (s *ResourceStore) ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]resource.ResourceClass, 0, len(s.classes))
	for _, rc := range s.classes {
		out = append(out, rc)
	}
	return out, nil
}

func (s *ResourceStore) UpdateResourceClass(ctx context.Context, rc resource.ResourceClass) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.classes[rc.ID]; !ok {
		return resource.ErrNotFound
	}
	s.classes[rc.ID] = rc
	return nil
}

func (s *ResourceStore) DeleteResourceClass(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.classes[id]; !ok {
		return resource.ErrNotFound
	}
	for _, set := range s.sets {
		if set.ResourceClassID == id {
			return resource.ErrConflict
		}
	}
	delete(s.classes, id)
	return nil
}

func (s *ResourceStore) CreateResourceSet(ctx context.Context, rs resource.ResourceSet) (resource.ResourceSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.insertSet(rs)
}

func (s *ResourceStore) insertSet(rs resource.ResourceSet) (resource.ResourceSet, error) {
	if _, ok := s.provisioners[rs.ProvisionerID]; !ok {
		return resource.ResourceSet{}, resource.ErrNotFound
	}

	class, ok := s.classes[rs.ResourceClassID]
	if !ok {
		return resource.ResourceSet{}, resource.ErrNotFound
	}

	name, err := class.ResolveSetName(rs.Name, s.setNames(rs.CourseID, 0))
	if err != nil {
		return resource.ResourceSet{}, err
	}
	rs.Name = name
	now := time.Now().UTC()
	for _, id := range rs.Dependencies {
		target, ok := s.sets[id]
		if !ok || target.Deleting || target.CourseID != rs.CourseID || !rs.OwnerType.CanUse(target.OwnerType) {
			return resource.ResourceSet{}, resource.ErrDependency
		}
		rs.BoundBy(target)
		if limit, err := target.OwnerLimit(); err != nil || limit != 1 {
			return resource.ResourceSet{}, resource.ErrAmbiguous
		}
	}
	if rs.ExpiredAt(now) {
		return resource.ResourceSet{}, resource.ErrExpired
	}
	rs.ID = s.nextSetID
	s.nextSetID++
	rs.CreatedAt = now
	rs.LastUpdated = now
	if rs.Spec == nil {
		rs.Spec = []byte("{}")
	}

	rs = cloneSet(rs)
	s.sets[rs.ID] = rs
	rs = cloneSet(rs)
	return rs, nil
}

func (s *ResourceStore) GetResourceSet(ctx context.Context, id int64) (resource.ResourceSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rs, ok := s.sets[id]
	if !ok {
		return resource.ResourceSet{}, resource.ErrNotFound
	}
	rs = cloneSet(rs)
	return rs, nil
}

func (s *ResourceStore) ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]resource.ResourceSet, 0)
	for _, rs := range s.sets {
		if rs.CourseID == courseID {
			rs.AllocationCount = s.count(rs.ID)
			rs = cloneSet(rs)
			out = append(out, rs)
		}
	}
	return out, nil
}

func (s *ResourceStore) ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]resource.ResourceSet, 0)
	for _, rs := range s.sets {
		if rs.ResourceClassID == resourceClassID {
			rs = cloneSet(rs)
			out = append(out, rs)
		}
	}
	return out, nil
}

func (s *ResourceStore) setNames(cid, except int64) map[string]bool {
	used := map[string]bool{}
	for _, set := range s.sets {
		if set.CourseID == cid && set.ID != except {
			used[set.Name] = true
		}
	}
	return used
}

func (s *ResourceStore) RenameResourceSet(ctx context.Context, cid, id int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	rs, ok := s.sets[id]
	if !ok || rs.CourseID != cid {
		return resource.ErrNotFound
	}
	if rs.Deleting {
		return resource.ErrSetDeleting
	}
	if name == "" {
		return resource.ErrInvalidSetName
	}
	if _, err := s.classes[rs.ResourceClassID].ResolveSetName(name, s.setNames(cid, id)); err != nil {
		return err
	}
	rs.Name = name
	rs.LastUpdated = time.Now().UTC()
	s.sets[id] = rs
	return nil
}

func (s *ResourceStore) UpdateResourceSet(ctx context.Context, rs resource.ResourceSet) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.provisioners[rs.ProvisionerID]; !ok {
		return resource.ErrNotFound
	}

	if s.sets[rs.ID].Deleting {
		return resource.ErrSetDeleting
	}
	old, ok := s.sets[rs.ID]
	if ok && (old.CourseID != rs.CourseID || old.ResourceClassID != rs.ResourceClassID || old.OwnerType != rs.OwnerType || old.ProvisionerID != rs.ProvisionerID || !maps.Equal(old.Dependencies, rs.Dependencies)) {
		return resource.ErrDependency
	}
	if !ok {
		return resource.ErrNotFound
	}
	if rs.Spec == nil {
		rs.Spec = []byte("{}")
	}

	if limit, err := rs.OwnerLimit(); err != nil || limit != 1 {
		for _, row := range s.sets {
			for _, id := range row.Dependencies {
				if id == rs.ID {
					return resource.ErrAmbiguous
				}
			}
		}
	}
	rs.Name = old.Name
	rs.ExpiresAt = old.ExpiresAt
	rs.LastUpdated = time.Now().UTC()
	rs = cloneSet(rs)
	s.sets[rs.ID] = rs
	return nil
}

func (s *ResourceStore) count(id int64) int {
	count := 0
	for _, r := range s.resources {
		if r.ResourceSetID == id {
			count++
		}
	}
	return count
}

func (s *ResourceStore) RemoveResourceSet(ctx context.Context, cid, id int64, opts resource.Removal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	set, ok := s.sets[id]
	if !ok || set.CourseID != cid || !set.OwnerType.Supported() {
		return resource.ErrNotFound
	}
	if set.Deleting {
		return nil
	}
	var sets []resource.ResourceSet
	for _, row := range s.sets {
		if row.CourseID == cid {
			row.AllocationCount = s.count(row.ID)
			sets = append(sets, row)
		}
	}
	plan := resource.Plan(id, sets)
	if err := plan.Check(opts); err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, target := range plan.IDs {
		row := s.sets[target]
		row.Deleting = true
		row.LastUpdated = now
		s.sets[target] = row
	}
	for rid, item := range s.resources {
		if row := s.sets[item.ResourceSetID]; row.CourseID == cid && row.Deleting {
			s.resources[rid] = requestRemoval(item, now)
		}
	}
	s.pruneSets(cid)
	return nil
}

// Remove empty leaves until no more prerequisites can be detached.
func (s *ResourceStore) pruneSets(cid int64) {
	for {
		referenced := map[int64]bool{}
		for _, row := range s.sets {
			for _, id := range row.Dependencies {
				referenced[id] = true
			}
		}
		removed := false
		for id, row := range s.sets {
			if row.CourseID == cid && row.Deleting && !referenced[id] && s.count(id) == 0 {
				delete(s.sets, id)
				delete(s.certificates, id)
				removed = true
			}
		}
		if !removed {
			return
		}
	}
}

func (s *ResourceStore) CreateResource(ctx context.Context, r resource.Resource) (resource.Resource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.sets[r.ResourceSetID].Dependencies) > 0 || len(r.Dependencies) > 0 {
		return resource.Resource{}, resource.ErrDependency
	}
	return s.createResource(r)
}
func (s *ResourceStore) createResource(r resource.Resource) (resource.Resource, error) {
	rs, ok := s.sets[r.ResourceSetID]
	if rs.ExpiredAt(time.Now()) {
		return resource.Resource{}, resource.ErrExpired
	}
	if rs.Deleting {
		return resource.Resource{}, resource.ErrSetDeleting
	}
	if !ok {
		return resource.Resource{}, resource.ErrNotFound
	}

	now := time.Now().UTC()
	if r.ID == 0 {
		r.ID = s.nextResourceID
		s.nextResourceID++
	} else if _, ok := s.resources[r.ID]; ok {
		return resource.Resource{}, resource.ErrConflict
	}
	if r.Phase == "" {
		r.Phase = resource.Active
		r.Generation = 1
		r.DesiredState = resource.Present
	}
	r.ResourceClassID = rs.ResourceClassID
	r.CreatedAt = now
	r.LastUpdated = now
	if r.Spec == nil {
		r.Spec = []byte("{}")
	}
	if r.Status == nil {
		r.Status = []byte("{}")
	}
	s.resources[r.ID] = r
	r.Dependencies = maps.Clone(r.Dependencies)
	return r, nil
}

func (s *ResourceStore) GetResource(ctx context.Context, id int64) (resource.Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	r, ok := s.resources[id]
	if !ok {
		return resource.Resource{}, resource.ErrNotFound
	}
	r.Dependencies = maps.Clone(r.Dependencies)
	r.HasDependents = s.hasDependents(id)
	return r, nil
}

func (s *ResourceStore) ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]resource.Resource, 0)
	for _, r := range s.resources {
		if r.ResourceSetID == resourceSetID {
			r.Dependencies = maps.Clone(r.Dependencies)
			r.HasDependents = s.hasDependents(r.ID)
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *ResourceStore) UpdateResource(ctx context.Context, r resource.Resource) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.resources[r.ID]
	if !ok {
		return resource.ErrNotFound
	}
	if r.Spec == nil {
		r.Spec = []byte("{}")
	}
	if r.Status == nil {
		r.Status = []byte("{}")
	}
	r.Dependencies = existing.Dependencies
	r.ResourceSetID = existing.ResourceSetID
	r.OwnerID = existing.OwnerID
	r.ResourceClassID = existing.ResourceClassID
	r.CreatedAt = existing.CreatedAt
	r.LastUpdated = time.Now().UTC()
	s.resources[r.ID] = r
	return nil
}

func (s *ResourceStore) DeleteResource(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.resources[id]; !ok {
		return resource.ErrNotFound
	}
	if s.hasDependents(id) {
		return resource.ErrDependents
	}
	setID := s.resources[id].ResourceSetID
	delete(s.resources, id)
	if s.sets[setID].Deleting {
		s.pruneSets(s.sets[setID].CourseID)
	}
	return nil
}

func (s *Store) EnsureResourceClass(ctx context.Context, c resource.ResourceClass) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	var match int64
	for id, existing := range r.classes {
		if existing.Name == c.Name && existing.Version == c.Version {
			if match != 0 {
				return resource.ErrConflict
			}
			match = id
		}
	}
	if match == 0 {
		match = r.nextClassID
		r.nextClassID++
	}
	c.ID = match
	r.classes[match] = c
	return nil
}

func cloneSet(rs resource.ResourceSet) resource.ResourceSet {
	rs.Dependencies = maps.Clone(rs.Dependencies)
	if rs.ExpiresAt != nil {
		end := *rs.ExpiresAt
		rs.ExpiresAt = &end
	}
	return rs
}
