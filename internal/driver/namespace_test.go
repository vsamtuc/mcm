package driver

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestNamespace(t *testing.T) {
	ctx := t.Context()
	d := Namespace{}
	reg, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Provisioners.Close()
	var mu sync.Mutex
	var obj kubeNamespace
	var posts, deletes int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("wrong credentials")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/version" {
			json.NewEncoder(w).Encode(map[string]string{"gitVersion": "v1.32.0"})
			return
		}
		if !strings.HasPrefix(r.URL.Path, namespacesPath) {
			t.Error("wrong path")
			w.WriteHeader(400)
			return
		}
		switch r.Method {
		case "GET":
			if obj.Metadata.UID == "" {
				w.WriteHeader(404)
				return
			}
			if r.URL.Path != namespacesPath+"/"+obj.Metadata.Name {
				t.Error("wrong namespace")
			}
		case "POST":
			posts++
			if r.URL.Path != namespacesPath ||
				json.NewDecoder(r.Body).Decode(&obj) != nil ||
				obj.Kind != "Namespace" ||
				obj.APIVersion != "v1" ||
				obj.Metadata.Labels[ownerLabel] == "" {
				t.Error("invalid manifest")
			}
			obj.Metadata.UID = "original"
			obj.Metadata.ResourceVersion = "19"
			w.WriteHeader(201)
		case "DELETE":
			var body struct{ Preconditions map[string]string }
			if json.NewDecoder(r.Body).Decode(&body) != nil ||
				body.Preconditions["uid"] != "original" ||
				body.Preconditions["resourceVersion"] != "19" {
				t.Error("missing preconditions")
			}
			deletes++
			obj.Metadata.DeletionTimestamp = "2026-01-01T00:00:00Z"
			w.WriteHeader(202)
		default:
			t.Error(r.Method)
		}
		json.NewEncoder(w).Encode(obj)
	}))
	defer server.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	raw, _ := json.Marshal(clusterConfig{
		Server:               server.URL,
		CertificateAuthority: string(ca),
		Token:                "test-token",
	})
	target := resource.ProvisionerRecord{ID: 2, Name: "teaching", Type: KubernetesType, Spec: raw}
	if err = reg.Provisioners.Health(ctx, target); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"server":"http://x","token":"abc"}`,
		`{"server":"https://x/path","token":"abc"}`,
		`{"server":"https://x","token":"abc","certificateAuthority":"bad"}`,
		`{"server":"https://x","token":"abc","insecure":true}`,
	} {
		if reg.Provisioners.ValidateSpec(KubernetesType, []byte(bad)) == nil {
			t.Fatal("accepted invalid cluster")
		}
	}
	if reg.Provisioners.ValidateChange(
		KubernetesType,
		raw,
		[]byte(`{"server":"https://different","token":"abc"}`),
	) == nil {
		t.Fatal("retargeted cluster")
	}
	set := resource.ResourceSet{
		OwnerType:     resource.OwnerTypeTeam,
		ProvisionerID: 2,
		Spec:          []byte(`{"prefix":"bad/target"}`),
	}
	if reg.ValidateSet(ctx, d, set, target) == nil {
		t.Fatal("invalid prefix")
	}
	set.Spec = []byte(`{"prefix":"lab"}`)
	if err = reg.ValidateSet(ctx, d, set, target); err != nil {
		t.Fatal(err)
	}
	claim := uuid.NewString()
	spec, err := reg.BuildSpec(ctx, d, SpecInput{
		ClaimID:    claim,
		Set:        set,
		ResourceID: 1,
		Course:     CourseInfo{Code: "CS101"},
		Team:       &TeamInfo{ID: 7, Name: "dragons"},
	})
	if err != nil {
		t.Fatal(err)
	}
	item := resource.Resource{ID: 1, Spec: spec, DesiredState: resource.Present}
	step := func(wantErr error, completed bool) {
		t.Helper()
		res, err := reg.Invoke(ctx, d, target, item, nil, nil)
		if !errors.Is(err, wantErr) {
			t.Fatalf("step: %v, want %v", err, wantErr)
		}
		if err != nil {
			return
		}
		if res.Completed != completed {
			t.Fatalf("unexpected result %+v", res)
		}
		item.Status = res.Status
	}
	step(nil, true)
	if item.PublicName() != "cs101-lab-t-dragons" {
		t.Fatal("missing public name")
	}
	item.Status = nil // Simulate a crash after the external write.
	step(nil, true)
	mu.Lock()
	obj.Metadata.Labels[ownerLabel] = "other"
	mu.Unlock()
	step(resource.ErrConflict, false)
	item.DesiredState = resource.Absent
	step(resource.ErrConflict, false)
	mu.Lock()
	obj.Metadata.Labels[ownerLabel] = claim
	obj.Metadata.UID = "replacement"
	mu.Unlock()
	step(resource.ErrConflict, false)
	mu.Lock()
	obj.Metadata.UID = "original"
	mu.Unlock()
	step(nil, false)
	step(nil, false)
	mu.Lock()
	obj = kubeNamespace{}
	mu.Unlock()
	step(nil, true)
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 || deletes != 1 {
		t.Fatalf("created %d, deleted %d", posts, deletes)
	}
}

func TestKubernetesRejectsRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" {
			t.Error("credential-bearing redirect followed")
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	raw, _ := json.Marshal(clusterConfig{
		Server:               server.URL,
		CertificateAuthority: string(ca),
		Token:                "test-token",
	})
	target, err := (KubernetesFactory{}).New(resource.ProvisionerRecord{Spec: raw})
	if err != nil {
		t.Fatal(err)
	}
	defer closeInstance(target)
	if err = target.Health(t.Context()); err != resource.ErrUnhealthy {
		t.Fatalf("expected sanitized health failure, got %v", err)
	}
}
