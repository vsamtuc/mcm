// Package driver dispatches resource operations by class name and version.
package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

var dependencyName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

type key struct{ name, version string }
type Registry struct {
	byClass      map[key]Driver
	classes      []resource.ResourceClass
	validators   map[key]compiled
	Provisioners *Provisioners
}

func New(drivers ...Driver) (*Registry, error) {
	return NewWithFactories([]ProvisionerFactory{
		NullFactory{},
		DemoFactory{},
		KubernetesFactory{},
		LocalKubernetesFactory{},
	}, drivers...)
}

func NewWithFactories(factories []ProvisionerFactory, drivers ...Driver) (*Registry, error) {
	pool, err := NewProvisioners(factories...)
	if err != nil {
		return nil, err
	}
	r := &Registry{Provisioners: pool, byClass: make(map[key]Driver), validators: map[key]compiled{}}
	for _, d := range drivers {
		if d == nil {
			return nil, fmt.Errorf("nil resource driver")
		}
		c := d.Class()
		if c.ID != 0 || strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Version) == "" {
			return nil, fmt.Errorf("invalid driver class %q version %q", c.Name, c.Version)
		}
		k := key{c.Name, c.Version}
		if _, exists := r.byClass[k]; exists {
			return nil, fmt.Errorf("duplicate driver for %s %s", c.Name, c.Version)
		}
		if len(c.OwnerTypes) == 0 || len(c.ProvisionerTypes) == 0 {
			return nil, fmt.Errorf("missing driver capabilities: %v", k)
		}
		for _, typ := range c.ProvisionerTypes {
			if _, ok := pool.factories[typ]; !ok {
				return nil, fmt.Errorf("driver %s requires unknown provisioner type %q", c.Name, typ)
			}
		}
		schemas := d.Schemas()
		var v compiled
		var err error
		if v.set, err = compile(schemas.SetSpec); err != nil {
			return nil, fmt.Errorf("%v set: %w", k, err)
		}
		if v.spec, err = compile(schemas.ResourceSpec); err != nil {
			return nil, fmt.Errorf("%v spec: %w", k, err)
		}
		if v.status, err = compile(schemas.ResourceStatus); err != nil {
			return nil, fmt.Errorf("%v status: %w", k, err)
		}
		if len(schemas.ResourceSecrets) > 0 {
			if v.secrets, err = compile(schemas.ResourceSecrets); err != nil {
				return nil, fmt.Errorf("%v secrets: %w", k, err)
			}
		}
		r.validators[k] = v
		r.byClass[k] = d
		r.classes = append(r.classes, c)
	}
	for _, c := range r.classes {
		for name, dep := range c.Dependencies {
			target, ok := r.byClass[key{dep.Class, dep.Version}]
			if !dependencyName.MatchString(name) || !ok || !validOwners(c, target.Class(), dep) {
				return nil, fmt.Errorf("invalid dependency %q for %s %s", name, c.Name, c.Version)
			}
		}
	}
	return r, nil
}

func validOwners(source, target resource.ResourceClass, dep resource.DependencyType) bool {
	if dep.Owners == nil {
		return slices.Contains(target.OwnerTypes, dep.Owner)
	}
	if dep.Owner != "" || len(dep.Owners) != len(source.OwnerTypes) {
		return false
	}
	for _, owner := range source.OwnerTypes {
		required := dep.OwnerFor(owner)
		if !owner.CanUse(required) || !slices.Contains(target.OwnerTypes, required) {
			return false
		}
	}
	return true
}

func (r *Registry) Lookup(c resource.ResourceClass) (Driver, bool) {
	if r == nil {
		return nil, false
	}
	d, ok := r.byClass[key{c.Name, c.Version}]
	return d, ok
}

type Catalog interface {
	EnsureResourceClass(context.Context, resource.ResourceClass) error
}

// Sync preserves the IDs of existing classes, including retired versions.
func (r *Registry) Sync(ctx context.Context, store Catalog) error {
	for _, c := range r.classes {
		if err := store.EnsureResourceClass(ctx, c); err != nil {
			return fmt.Errorf("register %s %s: %w", c.Name, c.Version, err)
		}
	}
	return nil
}

func (r *Registry) ValidateSet(
	ctx context.Context,
	d Driver,
	set resource.ResourceSet,
	p resource.ProvisionerRecord,
) error {
	c := d.Class()
	if !slices.Contains(c.OwnerTypes, set.OwnerType) ||
		!slices.Contains(c.ProvisionerTypes, p.Type) ||
		set.ProvisionerID != p.ID {
		return resource.ErrConfiguration
	}
	for name, id := range set.Dependencies {
		if _, ok := c.Dependencies[name]; !ok || id <= 0 {
			return resource.ErrDependency
		}
	}
	for name, dep := range c.Dependencies {
		if dep.Required && set.Dependencies[name] == 0 {
			return fmt.Errorf("%w: missing %s", resource.ErrDependency, name)
		}
	}
	if !r.Provisioners.Available(p.Type) {
		return resource.ErrUnavailable
	}
	if err := r.Provisioners.validate(p); err != nil {
		return err
	}
	if err := check(r.validators[key{c.Name, c.Version}].set, set.Spec); err != nil {
		return fmt.Errorf("%w: %v", resource.ErrConfiguration, err)
	}
	if c.Name == CredentialsClass && set.ExpiresAt != nil && time.Until(*set.ExpiresAt) < minimumWindow {
		return fmt.Errorf("%w: allow at least 11 minutes for certificate issuance", resource.ErrConfiguration)
	}
	if c.Name == CredentialsClass && !CertificateSigningEnabled(p) {
		return fmt.Errorf("%w: enable client certificate approval on the provisioner first", resource.ErrConfiguration)
	}
	return d.ValidateSet(ctx, set)
}
func (r *Registry) BuildSpec(ctx context.Context, d Driver, in SpecInput) (json.RawMessage, error) {
	spec, err := d.BuildSpec(ctx, in)
	if err != nil {
		return nil, err
	}
	c := d.Class()
	if err = check(r.validators[key{c.Name, c.Version}].spec, spec); err != nil {
		return nil, err
	}
	return spec, nil
}

// Invoke runs exactly one step. Waiting for the next step never holds the gate.
func (r *Registry) Invoke(
	ctx context.Context,
	d Driver,
	p resource.ProvisionerRecord,
	item resource.Resource,
	deps map[string]resource.Resource,
	secrets json.RawMessage,
) (out Result, err error) {
	c := d.Class()
	if !slices.Contains(c.ProvisionerTypes, p.Type) {
		return out, resource.ErrConfiguration
	}
	err = r.Provisioners.With(ctx, p, func(instance Provisioner) error {
		in := OperationInput{Secrets: secrets, Dependencies: deps, Resource: item, Provisioner: instance}
		var e error
		switch item.DesiredState {
		case resource.Present:
			out, e = d.Apply(ctx, in)
		case resource.Absent:
			out, e = d.Delete(ctx, in)
		default:
			return resource.ErrConfiguration
		}
		if e != nil {
			return e
		}
		if out.RequeueAfter < 0 ||
			(!out.Completed && out.RequeueAfter == 0) ||
			(item.DesiredState == resource.Absent && out.Completed && out.RequeueAfter != 0) {
			return fmt.Errorf("invalid driver requeue interval")
		}
		v := r.validators[key{c.Name, c.Version}]
		if out.Secrets != nil && (v.secrets == nil || check(v.secrets, out.Secrets) != nil) {
			return resource.ErrConfiguration
		}
		return check(v.status, out.Status)
	})
	return
}
