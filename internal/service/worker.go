package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// RunWorkers is owned by App. Wakeups reduce latency. The periodic database
// scan recovers interrupted work and work submitted on other replicas.
func (s *Service) RunWorkers(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, 8)
	s.notify()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
		now := time.Now()
		if err := s.store.ExpireGrants(ctx, now); err != nil && ctx.Err() == nil {
			slog.Error("resource expiration scan failed", "error", err)
		}
		jobs, err := s.store.DueResources(ctx, now)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("resource queue scan failed")
			}
			continue
		}
		for _, job := range jobs {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				op, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()
				if err := s.ProcessResource(op, job.ID); err != nil && !errors.Is(err, resource.ErrNotFound) && ctx.Err() == nil {
					slog.Error("resource operation failed", "resource_id", job.ID)
				}
			}()
		}
	}
}
func (s *Service) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// ProcessResource re-reads the intent after acquiring the provisioner lock.
// A stale queue entry cannot replay a completed operation.
func (s *Service) ProcessResource(ctx context.Context, id int64) error {
	item, err := s.store.GetResource(ctx, id)
	if err != nil {
		return err
	}
	set, err := s.store.GetResourceSet(ctx, item.ResourceSetID)
	if err != nil {
		return err
	}
	return s.store.WithProvisioner(ctx, set.ProvisionerID, func() error {
		r, err := s.store.GetResource(ctx, id)
		if err != nil {
			return err
		}
		if r.DesiredState == resource.Present && set.ExpiredAt(time.Now()) {
			return s.store.ExpireGrants(ctx, time.Now())
		}
		if r.NextAttempt == nil || r.NextAttempt.After(time.Now()) {
			return nil
		}
		// A queued job may predate a cascading release. Never invoke
		// Delete until the last dependent has actually disappeared.
		if r.DesiredState == resource.Absent && r.HasDependents {
			return nil
		}
		deps := map[string]resource.Resource{}
		for name, target := range r.Dependencies {
			dep, err := s.store.GetResource(ctx, target)
			if err != nil || dep.ResourceSetID != set.Dependencies[name] || r.DesiredState == resource.Present && (dep.Phase != resource.Active || dep.DesiredState != resource.Present) {
				return s.retry(ctx, r)
			}
			deps[name] = dep
		}
		if len(deps) != len(set.Dependencies) {
			return s.retry(ctx, r)
		}
		d, err := s.driverFor(ctx, set)
		if err != nil {
			return s.retry(ctx, r)
		}
		p, err := s.loadProvisioner(ctx, set.ProvisionerID)
		if err != nil {
			return s.retry(ctx, r)
		}
		if s.vault == nil && r.DesiredState == resource.Present && driver.RequiresSecrets(d, set) {
			return s.retry(ctx, r)
		}
		certificate := d.Class().Name == driver.CredentialsClass
		var previous json.RawMessage
		if r.SecretsCiphertext != "" {
			if s.vault == nil {
				return s.retry(ctx, r)
			}
			previous, err = s.vault.Decrypt(ctx, grantPurpose(r), r.SecretsCiphertext)
			if err != nil {
				return s.retry(ctx, r)
			}
		}
		if certificate && r.DesiredState == resource.Present && len(previous) == 0 {
			cached, err := s.store.CachedCertificate(ctx, r.ResourceSetID, r.OwnerID)
			if err != nil {
				return s.retry(ctx, r)
			}
			if cached != "" {
				previous, err = s.vault.Decrypt(ctx, certificatePurpose(r), cached)
				if err != nil {
					return s.retry(ctx, r)
				}
			}
		}
		result, err := s.drivers.Invoke(ctx, d, p, r, deps, previous)
		if err != nil {
			return s.retry(ctx, r)
		}
		if result.Secrets != nil {
			if s.vault == nil {
				return s.retry(ctx, r)
			}
			ciphertext, err := s.vault.Encrypt(ctx, grantPurpose(r), result.Secrets)
			if err != nil || ciphertext == "" {
				return s.retry(ctx, r)
			}
			r.SecretsCiphertext = ciphertext
			if certificate && result.Completed && r.DesiredState == resource.Present {
				expiry := driver.CertificateExpiry(result.Status)
				sealed, err := s.vault.Encrypt(ctx, certificatePurpose(r), result.Secrets)
				if err != nil || sealed == "" || expiry.IsZero() {
					return s.retry(ctx, r)
				}
				if err = s.store.CacheCertificate(ctx, r.ResourceSetID, r.OwnerID, expiry, sealed); err != nil {
					return s.retry(ctx, r)
				}
			}
		}
		r.Status = result.Status
		r.NextAttempt = nil
		if result.RequeueAfter > 0 {
			next := time.Now().Add(result.RequeueAfter)
			r.NextAttempt = &next
		}
		switch {
		case r.DesiredState == resource.Absent && result.Completed:
			err = s.store.DeleteResource(ctx, r.ID)
			if err == nil {
				s.notify()
			}
			return err
		case r.DesiredState == resource.Absent:
			r.Phase = resource.Deleting
		case result.Completed:
			r.Phase = resource.Active
		default:
			r.Phase = resource.Applying
		}
		if err = s.store.SaveProgress(ctx, r); err == nil {
			s.notify()
		}
		return err
	})
}
func (s *Service) retry(ctx context.Context, r resource.Resource) error {
	next := time.Now().Add(10 * time.Second)
	r.NextAttempt = &next
	r.Phase = resource.Failed
	if err := s.store.SaveProgress(ctx, r); err != nil {
		return err
	}
	if r.DesiredState == resource.Absent {
		return resource.ErrRelease
	}
	return resource.ErrProvision
}

func certificatePurpose(r resource.Resource) string {
	return fmt.Sprintf("kubernetes-credentials/%d/%d", r.ResourceSetID, r.OwnerID)
}
