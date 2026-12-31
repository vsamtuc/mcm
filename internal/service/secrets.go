package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

type SecretCipher interface {
	Encrypt(context.Context, string, json.RawMessage) (string, error)
	Decrypt(context.Context, string, string) (json.RawMessage, error)
}

// WithSecrets configures the service before starting any workers.
func (s *Service) WithSecrets(v SecretCipher) *Service { s.vault = v; return s }

type protectedSpec struct {
	Ciphertext string `json:"transit_ciphertext"`
}

func provisionerPurpose(p resource.ProvisionerRecord) string {
	return "provisioner/" + p.Type + "/" + p.Name
}
func grantPurpose(r resource.Resource) string {
	return fmt.Sprintf("grant/%d/%d/%d/%d", r.ResourceSetID, r.ID, r.OwnerID, r.TeamID)
}

func (s *Service) protectProvisioner(ctx context.Context, p resource.ProvisionerRecord) (resource.ProvisionerRecord, error) {
	// The local target has only public certificate settings. Its rotating token never leaves the pod.
	if p.Type == driver.LocalKubernetesType {
		return p, nil
	}
	if s.vault == nil {
		if p.Type == "demo" {
			return p, nil
		}
		return resource.ProvisionerRecord{}, resource.ErrSecretsUnavailable
	}
	text, err := s.vault.Encrypt(ctx, provisionerPurpose(p), p.Spec)
	if err != nil || text == "" {
		return resource.ProvisionerRecord{}, resource.ErrSecretsUnavailable
	}
	p.Spec, err = json.Marshal(protectedSpec{text})
	return p, err
}

func (s *Service) loadProvisioner(ctx context.Context, id int64) (resource.ProvisionerRecord, error) {
	p, err := s.store.GetProvisioner(ctx, id)
	if err != nil || p.Type == resource.NullType || p.Type == driver.LocalKubernetesType {
		return p, err
	}
	var spec protectedSpec
	if json.Unmarshal(p.Spec, &spec) != nil {
		return resource.ProvisionerRecord{}, resource.ErrConfiguration
	}
	// The shipped demo configuration has no private fields and predates Transit.
	if spec.Ciphertext == "" && p.Type == "demo" {
		return p, nil
	}
	if s.vault == nil || spec.Ciphertext == "" {
		return resource.ProvisionerRecord{}, resource.ErrSecretsUnavailable
	}
	p.Spec, err = s.vault.Decrypt(ctx, provisionerPurpose(p), spec.Ciphertext)
	if err != nil {
		return resource.ProvisionerRecord{}, resource.ErrSecretsUnavailable
	}
	return p, nil
}

func canReveal(set resource.ResourceSet, r resource.Resource) bool {
	return r.SecretsCiphertext != "" && r.Phase == resource.Active && r.DesiredState == resource.Present && !set.Deleting && !set.ExpiredAt(time.Now())
}

func (s *Service) accessibleSecrets(ctx context.Context, cid, id int64) (resource.Resource, error) {
	r, err := s.GetResource(ctx, id)
	if err != nil {
		return resource.Resource{}, err
	}
	set, err := s.store.GetResourceSet(ctx, r.ResourceSetID)
	if err != nil {
		return resource.Resource{}, err
	}
	if set.CourseID != cid || !set.OwnerType.Supported() {
		return resource.Resource{}, course.ErrForbidden
	}
	class, err := s.store.GetResourceClass(ctx, set.ResourceClassID)
	if err != nil {
		return resource.Resource{}, err
	}
	if class.Name == driver.CredentialsClass {
		if err = s.requireStudentOrAdmin(ctx, r.OwnerID); err != nil {
			return resource.Resource{}, err
		}
		if !driver.CertificateExpiry(r.Status).After(time.Now()) {
			return resource.Resource{}, resource.ErrNotFound
		}
	}
	if !canReveal(set, r) {
		return resource.Resource{}, resource.ErrNotFound
	}
	return r, nil
}

func (s *Service) GrantSecrets(ctx context.Context, cid, id int64) (json.RawMessage, error) {
	r, err := s.accessibleSecrets(ctx, cid, id)
	if err != nil {
		return nil, err
	}
	if s.vault == nil {
		return nil, resource.ErrSecretsUnavailable
	}
	secrets, err := s.vault.Decrypt(ctx, grantPurpose(r), r.SecretsCiphertext)
	if err != nil {
		return nil, resource.ErrSecretsUnavailable
	}
	// Transit can take seconds. Verify ownership and intent again before disclosure.
	current, err := s.accessibleSecrets(ctx, cid, id)
	if err != nil {
		return nil, err
	}
	if current.SecretsCiphertext != r.SecretsCiphertext {
		return nil, resource.ErrNotFound
	}
	u, _ := auth.UserFrom(ctx)
	slog.Info("grant credentials revealed", "actor", u.Subject, "course_id", cid, "grant_id", id)
	return secrets, nil
}
