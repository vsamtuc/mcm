package driver

import (
	"context"
	"encoding/json"

	"github.com/vsamtuc/mcm/pkg/resource"
)

// NullFactory supplies a real target to drivers that need no external service.
type NullFactory struct{}

func (NullFactory) Type() string            { return resource.NullType }
func (NullFactory) Schema() json.RawMessage { return schemaFor[struct{}]() }
func (NullFactory) New(record resource.ProvisionerRecord) (Provisioner, error) {
	if record.ID != 0 || record.Type != resource.NullType {
		return nil, resource.ErrConfiguration
	}
	return nullProvisioner{name: record.Name}, nil
}

type nullProvisioner struct{ name string }

func (nullProvisioner) ID() int64                        { return 0 }
func (p nullProvisioner) Name() string                   { return p.name }
func (nullProvisioner) Type() string                     { return resource.NullType }
func (nullProvisioner) Health(ctx context.Context) error { return ctx.Err() }
