package driver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

type testFactory struct {
	created, closed, checks atomic.Int32
}
type testSpec struct {
	Endpoint string `json:"endpoint" jsonschema:"minLength=1"`
}

func (*testFactory) Type() string            { return "test" }
func (*testFactory) Schema() json.RawMessage { return schemaFor[testSpec]() }
func (f *testFactory) New(record resource.ProvisionerRecord) (Provisioner, error) {
	var config testSpec
	if err := json.Unmarshal(record.Spec, &config); err != nil {
		return nil, err
	}
	f.created.Add(1)
	return &testTarget{id: record.ID, name: record.Name, endpoint: config.Endpoint, f: f}, nil
}

type testTarget struct {
	id             int64
	name, endpoint string
	f              *testFactory
}

func (p *testTarget) ID() int64                        { return p.id }
func (p *testTarget) Name() string                     { return p.name }
func (p *testTarget) Type() string                     { return "test" }
func (p *testTarget) Health(ctx context.Context) error { p.f.checks.Add(1); return ctx.Err() }
func (p *testTarget) Close() error                     { p.f.closed.Add(1); return nil }

func testPool(t *testing.T) (*Provisioners, *testFactory, resource.ProvisionerRecord) {
	t.Helper()
	f := &testFactory{}
	pool, err := NewProvisioners(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	return pool, f, resource.ProvisionerRecord{ID: 1, Type: "test", Name: "lab", Spec: []byte(`{"endpoint":"a"}`)}
}

func TestProvisionerSerialization(t *testing.T) {
	pool, f, p := testPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- pool.With(ctx, p, func(instance Provisioner) error {
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other := p
	other.ID++
	if err := pool.Health(ctx, other); err != nil {
		t.Fatal(err)
	}
	wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	if err := pool.Health(wait, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if f.checks.Load() != 1 {
		t.Fatal("health overlapped active operation")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := pool.Health(ctx, p); err != nil {
		t.Fatal(err)
	}
	if f.created.Load() != 2 {
		t.Fatal("expected one instance per target")
	}
}

func TestProvisionerReplacementAndShutdown(t *testing.T) {
	pool, f, p := testPool(t)
	ctx := t.Context()
	if err := pool.Health(ctx, p); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.Spec = []byte(`{"secret":"never returned"}`)
	if err := pool.Health(ctx, bad); err != resource.ErrConfiguration {
		t.Fatal(err)
	}
	if f.created.Load() != 1 || f.closed.Load() != 0 {
		t.Fatal("invalid configuration affected active target")
	}
	p.Spec = []byte(`{"endpoint":"b"}`)
	if err := pool.With(ctx, p, func(instance Provisioner) error {
		if f.closed.Load() != 1 || instance.(*testTarget).endpoint != "b" {
			t.Fatal("failed to replace target")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Start shutdown inside a live call. Wait for admission to stop before
	// returning, so the test cannot pass just because Close ran late.
	done := make(chan error, 1)
	if err := pool.With(ctx, p, func(Provisioner) error {
		go func() { done <- pool.Close() }()
		select {
		case <-pool.closing:
		case <-time.After(2 * time.Second):
			return errors.New("shutdown did not start")
		}
		if f.closed.Load() != 1 {
			t.Fatal("closed an active instance")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	if f.closed.Load() != 2 {
		t.Fatal("expected exactly one close per instance")
	}
	if err := pool.Health(ctx, p); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestProvisionerFactoryRegistration(t *testing.T) {
	if _, err := NewProvisioners(DemoFactory{}, DemoFactory{}); err == nil {
		t.Fatal("duplicate factory accepted")
	}
	if _, err := NewWithFactories(nil, Demo{}); err == nil {
		t.Fatal("missing factory accepted")
	}
	pool, err := NewProvisioners(DemoFactory{})
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Health(t.Context(), resource.ProvisionerRecord{
		ID:   1,
		Name: "demo",
		Type: "demo",
		Spec: []byte("{}"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNullProvisioner(t *testing.T) {
	pool, err := NewProvisioners(NullFactory{})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	p := resource.ProvisionerRecord{ID: 0, Name: "Null", Type: resource.NullType, Spec: []byte("{}")}
	if err = pool.Health(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	p.Spec = []byte(`{"unexpected":true}`)
	if err = pool.Health(t.Context(), p); err == nil {
		t.Fatal("Null accepted configuration")
	}
	p.Spec = []byte("{}")
	p.ID = 1
	if err = pool.Health(t.Context(), p); err == nil {
		t.Fatal("second Null identity accepted")
	}
}
