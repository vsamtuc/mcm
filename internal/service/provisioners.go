package service

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"unicode"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Service) ProvisionerTypes(ctx context.Context) ([]resource.ProvisionerType, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	if s.drivers == nil {
		return nil, resource.ErrUnavailable
	}
	return s.drivers.Provisioners.Types(), nil
}

func (s *Service) ListProvisioners(ctx context.Context) ([]resource.ProvisionerInfo, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.store.ListProvisioners(ctx)
}

func (s *Service) CourseProvisioners(ctx context.Context, cid, classID int64) ([]resource.ProvisionerInfo, error) {
	if err := s.requireCourseManager(ctx, cid); err != nil {
		return nil, err
	}
	d, err := s.driverFor(ctx, resource.ResourceSet{ResourceClassID: classID})
	if err != nil {
		return nil, err
	}
	all, err := s.store.ListProvisioners(ctx)
	if err != nil {
		return nil, err
	}
	class := d.Class()
	out := []resource.ProvisionerInfo{}
	for _, p := range all {
		if slices.Contains(class.ProvisionerTypes, p.Type) && s.drivers.Provisioners.Available(p.Type) {
			if class.Name == driver.CredentialsClass {
				target, err := s.loadProvisioner(ctx, p.ID)
				if err != nil || !driver.CertificateSigningEnabled(target) {
					continue
				}
			}
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Service) Provisioner(ctx context.Context, id int64) (resource.ProvisionerDetail, error) {
	if err := requireAdmin(ctx); err != nil {
		return resource.ProvisionerDetail{}, err
	}
	p, err := s.loadProvisioner(ctx, id)
	if err != nil {
		return resource.ProvisionerDetail{}, err
	}
	out := resource.ProvisionerDetail{ProvisionerInfo: p.Info()}
	// Only return validated public settings. The local cluster token is
	// mounted separately and never appears in the provisioner spec.
	switch p.Type {
	case "demo", resource.NullType, driver.LocalKubernetesType:
		// Validate as an existing record even if this server is outside Kubernetes.
		if s.drivers != nil && s.drivers.Provisioners.ValidateChange(p.Type, p.Spec, p.Spec) == nil {
			out.Spec = p.Spec
		}
	}
	return out, nil
}

func (s *Service) validateProvisioner(p resource.ProvisionerRecord, previous json.RawMessage) error {
	if p.Type == resource.NullType {
		return resource.ErrBuiltin
	}
	if s.drivers == nil || p.Name == "" || len(p.Name) > 128 || strings.ContainsFunc(p.Name, unicode.IsControl) {
		return resource.ErrProvisionerInput
	}
	return s.drivers.Provisioners.ValidateChange(p.Type, previous, p.Spec)
}

func (s *Service) CreateProvisioner(ctx context.Context, in resource.ProvisionerInput) (resource.ProvisionerInfo, error) {
	p := resource.ProvisionerRecord{Name: strings.TrimSpace(in.Name), Type: in.Type, Spec: in.Spec}
	if err := requireAdmin(ctx); err != nil {
		return resource.ProvisionerInfo{}, err
	}
	if p.Spec == nil {
		p.Spec = json.RawMessage("{}")
	}
	if err := s.validateProvisioner(p, nil); err != nil {
		return resource.ProvisionerInfo{}, err
	}
	p, err := s.protectProvisioner(ctx, p)
	if err != nil {
		return resource.ProvisionerInfo{}, err
	}
	p, err = s.store.CreateProvisioner(ctx, p)
	return p.Info(), err
}

// Workers skip busy targets. Interactive requests must report contention.
func (s *Service) withTarget(ctx context.Context, id int64, mutate bool, fn func(resource.ProvisionerRecord) error) error {
	if err := requireAdmin(ctx); err != nil {
		return err
	}
	if mutate && id == 0 {
		return resource.ErrBuiltin
	}
	if s.drivers == nil {
		return resource.ErrUnavailable
	}
	ran := false
	err := s.store.WithProvisioner(ctx, id, func() error {
		ran = true
		p, err := s.loadProvisioner(ctx, id)
		if err != nil {
			return err
		}
		if err = fn(p); err != nil {
			return err
		}
		if mutate && s.drivers.Provisioners.Discard(id) != nil {
			log.Printf("provisioner %d cleanup failed", id)
		}
		return nil
	})
	if !ran && err == nil {
		return resource.ErrBusy
	}
	return err
}

func (s *Service) UpdateProvisioner(ctx context.Context, id int64, in resource.ProvisionerInput) error {
	return s.withTarget(ctx, id, true, func(p resource.ProvisionerRecord) error {
		if (in.Type != "" && in.Type != p.Type) || (in.Name == "" && in.Spec == nil) {
			return resource.ErrProvisionerInput
		}
		if in.Name != "" {
			p.Name = strings.TrimSpace(in.Name)
		}
		previous := p.Spec
		if in.Spec != nil {
			p.Spec = in.Spec
		}
		if err := s.validateProvisioner(p, previous); err != nil {
			return err
		}
		p, err := s.protectProvisioner(ctx, p)
		if err != nil {
			return err
		}
		return s.store.UpdateProvisioner(ctx, p)
	})
}

func (s *Service) DeleteProvisioner(ctx context.Context, id int64) error {
	return s.withTarget(ctx, id, true, func(resource.ProvisionerRecord) error { return s.store.DeleteProvisioner(ctx, id) })
}

func (s *Service) CheckProvisioner(ctx context.Context, id int64) error {
	return s.withTarget(ctx, id, false, func(p resource.ProvisionerRecord) error {
		if s.drivers.Provisioners.Health(ctx, p) != nil {
			return resource.ErrUnhealthy
		}
		return nil
	})
}
