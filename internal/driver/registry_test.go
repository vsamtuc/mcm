package driver

import (
	"context"
	"errors"
	"testing"

	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestRegistration(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	d := Demo{}
	if _, err := New(d, d); err == nil {
		t.Fatal("duplicate allowed")
	}
	reg, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	old := d.Class()
	old.Version = "v0"
	if _, ok := reg.Lookup(old); ok {
		t.Fatal("wrong version")
	}
	if _, err := st.CreateResourceClass(ctx, old); err != nil {
		t.Fatal(err)
	}
	current := d.Class()
	current.Description = "old"
	row, err := st.CreateResourceClass(ctx, current)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := reg.Sync(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.ListResourceClasses(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("classes %v: %v", all, err)
	}
	got, err := st.GetResourceClass(ctx, row.ID)
	if err != nil || got.Description != d.Class().Description {
		t.Fatalf("class %v: %v", got, err)
	}
	if _, err := st.CreateResourceClass(ctx, current); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(reg.Sync(ctx, st), resource.ErrConflict) {
		t.Fatal("ambiguous registration")
	}
}

func TestDemo(t *testing.T) {
	ctx := t.Context()
	d := Demo{}
	reg, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	p := resource.ProvisionerRecord{ID: 1, Type: "demo", Name: "demo", Spec: []byte("{}")}
	set := resource.ResourceSet{ProvisionerID: 1, OwnerType: resource.OwnerTypeTeam}
	for _, bad := range []string{`{"unexpected":true}`, `{"limit":0}`, `{"prefix":2}`, `null`} {
		set.Spec = []byte(bad)
		if reg.ValidateSet(ctx, d, set, p) == nil {
			t.Fatal("accepted", bad)
		}
	}
	set.Spec = []byte(`{"deferred":true}`)
	if err = reg.ValidateSet(ctx, d, set, p); err != nil {
		t.Fatal(err)
	}
	spec, err := reg.BuildSpec(ctx, d, SpecInput{ResourceID: 7, Team: &TeamInfo{ID: 1}, Set: set})
	if err != nil {
		t.Fatal(err)
	}
	r := resource.Resource{ID: 7, Spec: spec}
	for _, state := range []resource.DesiredState{resource.Present, resource.Absent} {
		r.DesiredState = state
		for i := range 3 {
			out, err := reg.Invoke(ctx, d, p, r, nil, nil)
			if err != nil || out.Completed != (i > 0) || (out.RequeueAfter > 0) != (i == 0) {
				t.Fatal(out, err)
			}
			r.Status = out.Status
		}
	}
}

type invalidSecretDriver struct{ Demo }

func (invalidSecretDriver) Apply(context.Context, OperationInput) (Result, error) {
	return Result{
		Completed: true,
		Status:    []byte(`{"phase":"Applied"}`),
		Secrets:   []byte(`{"wrong":"sensitive-value"}`),
	}, nil
}

func TestPrivateOutputValidation(t *testing.T) {
	d := invalidSecretDriver{}
	reg, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Provisioners.Close()
	_, err = reg.Invoke(
		t.Context(),
		d,
		resource.ProvisionerRecord{Type: resource.NullType, Spec: []byte("{}")},
		resource.Resource{DesiredState: resource.Present},
		nil,
		nil,
	)
	if err != resource.ErrConfiguration {
		t.Fatal("invalid secrets must produce a sanitized error")
	}
}
