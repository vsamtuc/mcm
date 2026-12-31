package driver

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

type objectStatus struct {
	Phase      string `json:"phase" jsonschema:"enum=Applied,enum=DeletionPending,enum=Deleted"`
	UID        string `json:"uid,omitempty"`
	PublicName string `json:"public_name,omitempty"`
}
type kubeObject struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Rules      []policyRule    `json:"rules,omitempty"`
	Subjects   []rbacReference `json:"subjects,omitempty"`
	RoleRef    *rbacReference  `json:"roleRef,omitempty"`
	Metadata   struct {
		Namespace         string            `json:"namespace,omitempty"`
		Name              string            `json:"name"`
		Labels            map[string]string `json:"labels"`
		UID               string            `json:"uid,omitempty"`
		ResourceVersion   string            `json:"resourceVersion,omitempty"`
		DeletionTimestamp string            `json:"deletionTimestamp,omitempty"`
	} `json:"metadata"`
}

// objectStep creates once and recovers lost responses by ownership label.
// Deletion waits for absence and is guarded by UID and resourceVersion.
func (c *cluster) objectStep(
	ctx context.Context, in OperationInput, collection string,
	manifest kubeObject, claim string, remove bool,
) (Result, error) {
	var prior objectStatus
	if len(in.Resource.Status) > 0 && json.Unmarshal(in.Resource.Status, &prior) != nil {
		return Result{}, resource.ErrConfiguration
	}
	result := func(phase, uid string) (Result, error) {
		status, err := json.Marshal(objectStatus{Phase: phase, UID: uid, PublicName: manifest.Metadata.Name})
		r := Result{Status: status, Completed: phase != "DeletionPending"}
		if !r.Completed {
			r.RequeueAfter = 2 * time.Second
		}
		return r, err
	}
	path := collection + "/" + manifest.Metadata.Name
	var object kubeObject
	code, err := c.request(ctx, http.MethodGet, path, nil, &object)
	if err != nil {
		return Result{}, err
	}
	if code == http.StatusNotFound {
		if remove {
			return result("Deleted", prior.UID)
		}
		// A lost create response is recovered by the next GET. Never patch
		// an object already occupying the name.
		manifest.Metadata.Labels = map[string]string{
			ownerLabel:                     claim,
			"app.kubernetes.io/managed-by": "mcm",
		}
		code, err = c.request(ctx, http.MethodPost, collection, manifest, &object)
		if err != nil || code != http.StatusCreated {
			return Result{}, resource.ErrProvision
		}
	} else if code != http.StatusOK {
		return Result{}, resource.ErrUnavailable
	}
	meta := object.Metadata
	if meta.Name != manifest.Metadata.Name ||
		meta.Namespace != manifest.Metadata.Namespace ||
		meta.UID == "" ||
		meta.Labels[ownerLabel] != claim ||
		(prior.UID != "" && prior.UID != meta.UID) {
		return Result{}, resource.ErrConflict
	}
	if !remove {
		if !sameAccess(object, manifest) {
			return Result{}, resource.ErrConflict
		}
		if meta.DeletionTimestamp != "" {
			return Result{}, resource.ErrProvision
		}
		return result("Applied", meta.UID)
	}
	if meta.DeletionTimestamp == "" {
		if meta.ResourceVersion == "" {
			return Result{}, resource.ErrRelease
		}
		// Protect against object replacement or ownership changes between GET and DELETE.
		opts := map[string]any{
			"apiVersion": "v1",
			"kind":       "DeleteOptions",
			"preconditions": map[string]string{
				"uid":             meta.UID,
				"resourceVersion": meta.ResourceVersion,
			},
		}
		code, err = c.request(ctx, http.MethodDelete, path, opts, nil)
		if err != nil {
			return Result{}, err
		}
		if code == http.StatusNotFound {
			return result("Deleted", meta.UID)
		}
		if code != http.StatusOK && code != http.StatusAccepted {
			return Result{}, resource.ErrRelease
		}
	}
	return result("DeletionPending", meta.UID)
}
