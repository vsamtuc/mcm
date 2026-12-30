package driver

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/naming"
	"github.com/vsamtuc/mcm/pkg/resource"
)

const (
	namespacesPath = "/api/v1/namespaces"
	ownerLabel     = "mcm.vsamtuc.org/grant"
)

type Namespace struct{}

type namespaceSet struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"minimum=1,default=1,description=Maximum namespaces per owner"`
	Prefix string `json:"prefix,omitempty" jsonschema:"minLength=1,maxLength=12,pattern=^[a-z][a-z0-9]*$,description=Optional lab prefix after the course code"`
}

type namespaceSpec struct {
	Name  string `json:"name" jsonschema:"maxLength=63,pattern=^[a-z]([a-z0-9-]*[a-z0-9])?$"`
	Claim string `json:"claim" jsonschema:"format=uuid"`
}

type namespaceStatus struct {
	Phase      string `json:"phase" jsonschema:"enum=Applied,enum=DeletionPending,enum=Deleted"`
	UID        string `json:"uid,omitempty"`
	PublicName string `json:"public_name,omitempty"`
}
type kubeNamespace struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name              string            `json:"name"`
		Labels            map[string]string `json:"labels"`
		UID               string            `json:"uid,omitempty"`
		ResourceVersion   string            `json:"resourceVersion,omitempty"`
		DeletionTimestamp string            `json:"deletionTimestamp,omitempty"`
	} `json:"metadata"`
}

func (Namespace) Class() resource.ResourceClass {
	return resource.ResourceClass{
		Name:    "kubernetes-namespace",
		Version: "v1",
		Description: "Kubernetes namespace. Release deletes the namespace and its contents. " +
			"Access permissions are managed separately.",
		OwnerTypes: []resource.ResourceOwnerType{
			resource.OwnerTypeTeam,
			resource.OwnerTypeStudent,
			resource.OwnerTypeStudentInTeam,
		},
		ProvisionerTypes: []string{KubernetesType, LocalKubernetesType},
	}
}

func (Namespace) Schemas() Schemas {
	return Schemas{
		SetSpec:        schemaFor[namespaceSet](),
		ResourceSpec:   schemaFor[namespaceSpec](),
		ResourceStatus: schemaFor[namespaceStatus](),
	}
}

func (Namespace) ValidateSet(context.Context, resource.ResourceSet) error { return nil }

func (Namespace) BuildSpec(_ context.Context, in SpecInput) (json.RawMessage, error) {
	var seed namespaceSet
	if json.Unmarshal(in.Set.Spec, &seed) != nil ||
		in.ClaimID == "" ||
		(in.Team == nil && in.Student == nil) {
		return nil, resource.ErrConfiguration
	}
	if _, err := uuid.Parse(in.ClaimID); err != nil {
		return nil, resource.ErrConfiguration
	}
	var team, student string
	if in.Team != nil {
		team = naming.Component(in.Team.Name, "team-"+strconv.FormatInt(in.Team.ID, 10))
	}
	if in.Student != nil {
		student = naming.Component(in.Student.Username, "student-"+strconv.FormatInt(in.Student.ID, 10))
	}
	name := naming.ResourceName(in.Course.Code, seed.Prefix, team, student, in.TakenNames)
	return json.Marshal(namespaceSpec{Name: name, Claim: in.ClaimID})
}

func (Namespace) Apply(ctx context.Context, in OperationInput) (Result, error) {
	return namespaceStep(ctx, in, false)
}

func (Namespace) Delete(ctx context.Context, in OperationInput) (Result, error) {
	return namespaceStep(ctx, in, true)
}

func namespaceStep(ctx context.Context, in OperationInput, remove bool) (Result, error) {
	c, ok := in.Provisioner.(*cluster)
	var spec namespaceSpec
	var prior namespaceStatus
	if !ok ||
		json.Unmarshal(in.Resource.Spec, &spec) != nil ||
		!naming.ValidLabel(spec.Name) ||
		strings.HasPrefix(spec.Name, "kube-") ||
		spec.Claim == "" {
		return Result{}, resource.ErrConfiguration
	}
	if len(in.Resource.Status) > 0 && json.Unmarshal(in.Resource.Status, &prior) != nil {
		return Result{}, resource.ErrConfiguration
	}
	result := func(phase, uid string) (Result, error) {
		status, err := json.Marshal(namespaceStatus{Phase: phase, UID: uid, PublicName: spec.Name})
		r := Result{Status: status, Completed: phase != "DeletionPending"}
		if !r.Completed {
			r.RequeueAfter = 2 * time.Second
		}
		return r, err
	}
	path := namespacesPath + "/" + spec.Name
	var object kubeNamespace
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
		manifest := kubeNamespace{APIVersion: "v1", Kind: "Namespace"}
		manifest.Metadata.Name = spec.Name
		manifest.Metadata.Labels = map[string]string{
			ownerLabel:                     spec.Claim,
			"app.kubernetes.io/managed-by": "mcm",
		}
		code, err = c.request(ctx, http.MethodPost, namespacesPath, manifest, &object)
		if err != nil || code != http.StatusCreated {
			return Result{}, resource.ErrProvision
		}
	} else if code != http.StatusOK {
		return Result{}, resource.ErrUnavailable
	}
	meta := object.Metadata
	if meta.Name != spec.Name ||
		meta.UID == "" ||
		meta.Labels[ownerLabel] != spec.Claim ||
		(prior.UID != "" && prior.UID != meta.UID) {
		return Result{}, resource.ErrConflict
	}
	if !remove {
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
