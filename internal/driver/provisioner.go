package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	validate "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// Provisioner is a runtime target shared by compatible drivers. MCM serializes
// access, including Health and optional io.Closer cleanup. Implementations
// need not be thread-safe. Close only releases local resources.
type Provisioner interface {
	ID() int64
	Name() string
	Type() string
	Health(context.Context) error
}

// ProvisionerFactory reconstructs a target from a validated, generic record.
// New may run concurrently for different IDs. It owns initialization and
// cleanup on construction failure. Credentials must stay private.
type ProvisionerFactory interface {
	Type() string
	Schema() json.RawMessage
	New(resource.ProvisionerRecord) (Provisioner, error)
}

type factoryEntry struct {
	factory ProvisionerFactory
	schema  *validate.Schema
}

type slot struct {
	token    chan struct{}
	record   resource.ProvisionerRecord
	instance Provisioner
}

// Provisioners owns one gate per provisioner ID, independent of driver.
type Provisioners struct {
	factories map[string]factoryEntry
	mu        sync.Mutex
	slots     map[int64]*slot
	closing   chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func NewProvisioners(factories ...ProvisionerFactory) (*Provisioners, error) {
	p := &Provisioners{closing: make(chan struct{}), factories: map[string]factoryEntry{}, slots: map[int64]*slot{}}
	for _, f := range factories {
		if f == nil || strings.TrimSpace(f.Type()) == "" {
			return nil, errors.New("missing provisioner type")
		}
		typ := f.Type()
		if _, ok := p.factories[typ]; ok {
			return nil, fmt.Errorf("duplicate provisioner type %q", typ)
		}
		schema, err := compile(f.Schema())
		if err != nil {
			return nil, fmt.Errorf("provisioner %q schema: %w", typ, err)
		}
		p.factories[typ] = factoryEntry{factory: f, schema: schema}
	}
	return p, nil
}

func (p *Provisioners) validate(record resource.ProvisionerRecord) error {
	entry, ok := p.factories[record.Type]
	// Schema errors may contain submitted credentials.
	if !ok ||
		record.ID < 0 ||
		(record.ID == 0) != (record.Type == resource.NullType) ||
		check(entry.schema, record.Spec) != nil {
		return resource.ErrConfiguration
	}
	return nil
}

// With lends one instance for the callback. Do not retain it after return.
func (p *Provisioners) With(
	ctx context.Context,
	record resource.ProvisionerRecord,
	fn func(Provisioner) error,
) error {
	if err := p.validate(record); err != nil {
		return err
	}
	p.mu.Lock()
	if p.slots == nil {
		p.mu.Unlock()
		return io.ErrClosedPipe
	}
	s := p.slots[record.ID]
	if s == nil {
		s = &slot{token: make(chan struct{}, 1)}
		p.slots[record.ID] = s
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.closing:
		return io.ErrClosedPipe
	case s.token <- struct{}{}:
	}
	defer func() { <-s.token }()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-p.closing:
		return io.ErrClosedPipe
	default:
	}
	if s.instance != nil && s.record.Type != record.Type {
		return fmt.Errorf("provisioner type changed: %w", resource.ErrConfiguration)
	}
	if s.instance == nil || s.record.Name != record.Name || !bytes.Equal(s.record.Spec, record.Spec) {
		if err := s.close(); err != nil {
			return err
		}
		record.Spec = bytes.Clone(record.Spec)
		instance, err := p.factories[record.Type].factory.New(record)
		if err != nil {
			return err
		}
		if instance == nil ||
			instance.ID() != record.ID ||
			instance.Type() != record.Type ||
			instance.Name() != record.Name {
			return errors.Join(resource.ErrConfiguration, closeInstance(instance))
		}
		s.record, s.instance = record, instance
	}
	return fn(s.instance)
}

func (p *Provisioners) Health(ctx context.Context, record resource.ProvisionerRecord) error {
	return p.With(ctx, record, func(instance Provisioner) error { return instance.Health(ctx) })
}

func closeInstance(instance Provisioner) error {
	if c, ok := instance.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (s *slot) close() error {
	old := s.instance
	s.instance = nil
	s.record = resource.ProvisionerRecord{}
	return closeInstance(old)
}

// Close stops admission, drains in-flight callbacks and closes each target once.
func (p *Provisioners) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		slots := p.slots
		p.slots = nil
		if p.closing != nil {
			close(p.closing)
		}
		p.mu.Unlock()
		for _, s := range slots {
			s.token <- struct{}{}
			p.closeErr = errors.Join(p.closeErr, s.close())
			<-s.token
		}
	})
	return p.closeErr
}

// Available checks runtime prerequisites without contacting a provisioner.
// Retain factories for persisted records even when their environment is absent.
func (p *Provisioners) Available(typ string) bool {
	entry, ok := p.factories[typ]
	if !ok {
		return false
	}
	if f, ok := entry.factory.(interface{ Available() bool }); ok {
		return f.Available()
	}
	return true
}

// Types lists registered configuration contracts in stable order.
func (p *Provisioners) Types() []resource.ProvisionerType {
	out := make([]resource.ProvisionerType, 0, len(p.factories))
	for typ, e := range p.factories {
		if !p.Available(typ) {
			continue
		}
		out = append(out, resource.ProvisionerType{Type: typ, Schema: e.factory.Schema()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out
}

func (p *Provisioners) ValidateSpec(typ string, spec json.RawMessage) error {
	return p.ValidateChange(typ, nil, spec)
}

func (p *Provisioners) ValidateChange(typ string, previous, spec json.RawMessage) error {
	entry, ok := p.factories[typ]
	if !ok || check(entry.schema, spec) != nil {
		return resource.ErrProvisionerInput
	}
	if previous == nil && !p.Available(typ) {
		return resource.ErrUnavailable
	}
	if validator, ok := entry.factory.(interface {
		ValidateConfig(json.RawMessage, json.RawMessage) error
	}); ok {
		return validator.ValidateConfig(previous, spec)
	}
	return nil
}

// Discard drops cached state after a committed configuration change. Call
// while holding the same store lock as workers and health checks.
func (p *Provisioners) Discard(id int64) error {
	p.mu.Lock()
	s := p.slots[id]
	p.mu.Unlock()
	if s == nil {
		return nil
	}
	s.token <- struct{}{}
	defer func() { <-s.token }()
	return s.close()
}
