package driver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestCertificatePolicy(t *testing.T) {
	ctx := t.Context()
	d := KubernetesCredentials{}
	reg, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Provisioners.Close()
	end := time.Now().Add(time.Hour)
	p := resource.ProvisionerRecord{
		ID: 2, Type: KubernetesType, Name: "students",
		Spec: []byte(`{"server":"https://cluster.invalid","token":"fake","approveClientCSRs":true}`),
	}
	set := resource.ResourceSet{
		ID: 1, ProvisionerID: p.ID, ExpiresAt: &end, Spec: []byte("{}"), OwnerType: resource.OwnerTypeStudent,
	}
	if err = reg.ValidateSet(ctx, d, set, p); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*resource.ResourceSet){
		func(s *resource.ResourceSet) { s.OwnerType = resource.OwnerTypeTeam },
		func(s *resource.ResourceSet) { s.OwnerType = resource.OwnerTypeStudentInTeam },
		func(s *resource.ResourceSet) { s.ExpiresAt = nil },
		func(s *resource.ResourceSet) { soon := time.Now().Add(time.Minute); s.ExpiresAt = &soon },
		func(s *resource.ResourceSet) { s.Spec = []byte(`{"limit":2}`) },
		func(s *resource.ResourceSet) { s.Spec = []byte(`{"prefix":"other"}`) },
		func(s *resource.ResourceSet) { s.Spec = []byte(`{"approveClientCSRs":true}`) },
	} {
		bad := set
		change(&bad)
		if reg.ValidateSet(ctx, d, bad, p) == nil {
			t.Fatal("invalid set accepted", bad)
		}
	}
	p.Spec = []byte(`{"server":"https://cluster.invalid","token":"fake"}`)
	if reg.ValidateSet(ctx, d, set, p) == nil {
		t.Fatal("implicit signing enabled")
	}
}

func TestRefuseUnverifiedRequest(t *testing.T) {
	spec := certificateSpec{Username: "mcm:alice", Claim: uuid.NewString(), Deadline: time.Now().Add(time.Hour)}
	for name, change := range map[string]func(*signingRequest){
		"request":  func(r *signingRequest) { r.Spec.Request = []byte("different") },
		"signer":   func(r *signingRequest) { r.Spec.Signer = "other" },
		"usage":    func(r *signingRequest) { r.Spec.Usages = append(r.Spec.Usages, "server auth") },
		"duration": func(r *signingRequest) { r.Spec.Seconds = 8000 },
		"label":    func(r *signingRequest) { r.Metadata.Labels = nil },
		"version":  func(r *signingRequest) { r.Metadata.Version = "" },
		"denied":   func(r *signingRequest) { r.Status.Conditions = []signingCondition{{Type: "Denied", Status: "True"}} },
	} {
		t.Run(name, func(t *testing.T) {
			req := spec.newRequest("expected")
			req.Metadata.UID = "observed"
			req.Metadata.Version = "8"
			change(&req)
			c := testSigner(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("modified unverified CSR")
				}
				json.NewEncoder(w).Encode(req)
			})
			if _, err := c.issue(t.Context(), spec, "expected"); err == nil {
				t.Fatal("accepted unverified CSR")
			}
		})
	}
}

func testSigner(t *testing.T, f http.HandlerFunc) *cluster {
	server := httptest.NewTLSServer(f)
	t.Cleanup(server.Close)
	return &cluster{client: server.Client(), server: server.URL, options: CertificateOptions{Approve: true}}
}

func TestResumeApproval(t *testing.T) {
	spec := certificateSpec{Username: "mcm:alice", Claim: uuid.NewString(), Deadline: time.Now().Add(time.Hour)}
	req := spec.newRequest("expected")
	req.Metadata.UID = "observed"
	req.Metadata.Version = "8"
	updates := make(chan struct{}, 1)
	c := testSigner(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			json.NewEncoder(w).Encode(req)
		case http.MethodPut:
			var got signingRequest
			if json.NewDecoder(r.Body).Decode(&got) != nil || got.Metadata.Version != "8" ||
				got.Metadata.UID != "observed" || len(got.Status.Conditions) != 1 ||
				got.Status.Conditions[0].Type != "Approved" || r.URL.Path != csrPath+"/"+spec.requestName()+"/approval" {
				t.Error("approval lost request identity")
			}
			updates <- struct{}{}
		default:
			t.Error("duplicated CSR")
		}
	})
	if _, err := c.issue(context.Background(), spec, "expected"); err != nil || len(updates) != 1 {
		t.Fatal(err)
	}
}
