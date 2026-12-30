package resource

import (
	"encoding/json"
	"errors"
)

const NullType = "null"

var (
	ErrProvisionerInput = errors.New("invalid provisioner name, type or JSON configuration")
	ErrBuiltin          = errors.New("the built-in Null provisioner cannot be changed")
	ErrInUse            = errors.New("provisioner is referenced by a resource set")
	ErrBusy             = errors.New("provisioner busy, retry shortly")
	ErrUnhealthy        = errors.New("provisioner health check failed")
	ErrDuplicateName    = errors.New("provisioner name already exists")
)

// ProvisionerInfo is safe for course managers. Configuration stays private.
type ProvisionerInfo struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

func (r ProvisionerRecord) Info() ProvisionerInfo {
	return ProvisionerInfo{ID: r.ID, Name: r.Name, Type: r.Type}
}

type ProvisionerType struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

// ProvisionerInput is used for creation and updates. Omitting spec on
// update keeps the existing configuration. Type cannot change.
type ProvisionerInput struct {
	Name string          `json:"name"`
	Type string          `json:"type,omitempty"`
	Spec json.RawMessage `json:"spec,omitempty"`
}

type ProvisionerDetail struct {
	ProvisionerInfo
	Spec json.RawMessage `json:"spec,omitempty"`
}
