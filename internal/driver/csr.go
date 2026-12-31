package driver

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/resource"
)

const (
	csrPath      = "/apis/certificates.k8s.io/v1/certificatesigningrequests"
	clientSigner = "kubernetes.io/kube-apiserver-client"
	// Kubernetes accepts relative lifetimes of at least ten minutes. Leave
	// room for signing latency and verify the actual NotAfter before disclosure.
	signingMargin = time.Minute
	minimumWindow = 10*time.Minute + signingMargin
)

type signingRequest struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name    string            `json:"name"`
		UID     string            `json:"uid,omitempty"`
		Version string            `json:"resourceVersion,omitempty"`
		Labels  map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Request []byte   `json:"request"`
		Signer  string   `json:"signerName"`
		Usages  []string `json:"usages"`
		Seconds int64    `json:"expirationSeconds"`
	} `json:"spec"`
	Status struct {
		Conditions  []signingCondition `json:"conditions,omitempty"`
		Certificate []byte             `json:"certificate,omitempty"`
	} `json:"status,omitempty"`
}

type signingCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

func (s certificateSpec) requestName() string { return "mcm-" + s.Claim }

func (s certificateSpec) newRequest(request string) signingRequest {
	req := signingRequest{
		APIVersion: "certificates.k8s.io/v1", Kind: "CertificateSigningRequest",
	}
	req.Metadata.Name = s.requestName()
	req.Metadata.Labels = map[string]string{ownerLabel: s.Claim}
	req.Spec.Request = []byte(request)
	req.Spec.Signer = clientSigner
	req.Spec.Usages = []string{"client auth"}
	req.Spec.Seconds = min(int64((time.Until(s.Deadline)-signingMargin)/time.Second), 1<<31-1)
	return req
}

func (r signingRequest) ownedBy(s certificateSpec) bool {
	return r.Metadata.Name == s.requestName() && r.Metadata.Labels[ownerLabel] == s.Claim &&
		r.Metadata.UID != "" && r.Metadata.Version != ""
}

func (c *cluster) issue(ctx context.Context, s certificateSpec, request string) ([]byte, error) {
	if request == "" || !c.options.Approve {
		return nil, resource.ErrConfiguration
	}
	path := csrPath + "/" + s.requestName()
	var current signingRequest
	code, err := c.request(ctx, http.MethodGet, path, nil, &current)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		wanted := s.newRequest(request)
		if wanted.Spec.Seconds < 600 {
			return nil, resource.ErrExpired
		}
		code, err = c.request(ctx, http.MethodPost, csrPath, wanted, &current)
		if err != nil || code != http.StatusCreated {
			return nil, resource.ErrProvision
		}
	} else if code != http.StatusOK {
		return nil, resource.ErrProvision
	}

	// Compare the entire PEM to the locally generated, encrypted CSR. Never
	// approve on the strength of a name, label or common name alone.
	if !current.ownedBy(s) || string(current.Spec.Request) != request ||
		current.Spec.Signer != clientSigner || !slices.Equal(current.Spec.Usages, []string{"client auth"}) ||
		current.Spec.Seconds < 600 {
		return nil, resource.ErrConflict
	}
	approved := false
	for _, condition := range current.Status.Conditions {
		switch condition.Type {
		case "Denied", "Failed":
			return nil, resource.ErrProvision
		case "Approved":
			approved = condition.Status == "True"
		}
	}
	if approved {
		return current.Status.Certificate, nil
	}
	if current.Spec.Seconds > int64(time.Until(s.Deadline)/time.Second) ||
		len(current.Status.Certificate) > 0 {
		return nil, resource.ErrConflict
	}

	// PUT carries the UID and resourceVersion from the verified object.
	current.Status.Conditions = append(current.Status.Conditions, signingCondition{
		Type: "Approved", Status: "True", Reason: "MCMVerified",
		Message: "Verified the MCM student client certificate request",
	})
	code, err = c.request(ctx, http.MethodPut, path+"/approval", current, nil)
	if err != nil || code != http.StatusOK {
		return nil, resource.ErrProvision
	}
	return nil, nil
}

// Removing the request cannot revoke an already issued certificate.
func (KubernetesCredentials) Delete(ctx context.Context, in OperationInput) (Result, error) {
	c, ok := in.Provisioner.(*cluster)
	var s certificateSpec
	if !ok || json.Unmarshal(in.Resource.Spec, &s) != nil || uuid.Validate(s.Claim) != nil {
		return Result{}, resource.ErrConfiguration
	}
	path := csrPath + "/" + s.requestName()
	var current signingRequest
	code, err := c.request(ctx, http.MethodGet, path, nil, &current)
	if err != nil {
		return Result{}, err
	}
	if code == http.StatusOK {
		if !current.ownedBy(s) {
			return Result{}, resource.ErrConflict
		}
		opts := map[string]any{
			"apiVersion": "v1", "kind": "DeleteOptions",
			"preconditions": map[string]string{"uid": current.Metadata.UID, "resourceVersion": current.Metadata.Version},
		}
		code, err = c.request(ctx, http.MethodDelete, path, opts, nil)
		if err != nil {
			return Result{}, err
		}
	}
	if code != http.StatusNotFound && code != http.StatusOK && code != http.StatusAccepted {
		return Result{}, resource.ErrRelease
	}
	return certificateResult(certificateStatus{Phase: "Released"}, nil)
}
