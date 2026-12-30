package memory

import (
	"bytes"
	"context"

	"github.com/vsamtuc/mcm/pkg/resource"
	"sort"
)

func (s *Store) GetProvisioner(ctx context.Context, id int64) (resource.ProvisionerRecord, error) {
	r := s.resources
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.provisioners[id]
	if !ok {
		return p, resource.ErrNotFound
	}
	p.Spec = bytes.Clone(p.Spec)
	return p, nil
}

func (s *Store) ListProvisioners(ctx context.Context) ([]resource.ProvisionerInfo, error) {
	r := s.resources
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]resource.ProvisionerInfo, 0, len(r.provisioners))
	for _, p := range r.provisioners {
		out = append(out, p.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) CreateProvisioner(ctx context.Context, p resource.ProvisionerRecord) (resource.ProvisionerRecord, error) {
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	p.ID = r.nextProvisionerID
	if err := r.saveProvisioner(p); err != nil {
		return resource.ProvisionerRecord{}, err
	}
	r.nextProvisionerID++
	return p, nil
}

func (s *Store) UpdateProvisioner(ctx context.Context, p resource.ProvisionerRecord) error {
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.provisioners[p.ID]
	if !ok {
		return resource.ErrNotFound
	}
	if old.Type != p.Type {
		return resource.ErrProvisionerInput
	}
	return r.saveProvisioner(p)
}

func (r *ResourceStore) saveProvisioner(p resource.ProvisionerRecord) error {
	if p.ID == 0 || p.Type == resource.NullType {
		return resource.ErrBuiltin
	}
	for id, q := range r.provisioners {
		if id != p.ID && p.Name == q.Name {
			return resource.ErrDuplicateName
		}
	}
	p.Spec = bytes.Clone(p.Spec)
	r.provisioners[p.ID] = p
	return nil
}

func (s *Store) DeleteProvisioner(ctx context.Context, id int64) error {
	if id == 0 {
		return resource.ErrBuiltin
	}
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.provisioners[id]; !ok {
		return resource.ErrNotFound
	}
	for _, set := range r.sets {
		if set.ProvisionerID == id {
			return resource.ErrInUse
		}
	}
	delete(r.provisioners, id)
	return nil
}
