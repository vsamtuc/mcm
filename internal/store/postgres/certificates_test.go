package postgres

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	testpg "github.com/vsamtuc/mcm/internal/testsupport/postgres"
	"github.com/vsamtuc/mcm/internal/testsupport/secret"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

func TestStudentCertificates(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseCertificates(t, memory.New()) })
	t.Run("postgres", func(t *testing.T) {
		if testing.Short() {
			t.Skip("requires PostgreSQL")
		}
		db := openDB(t, testpg.Start(t.Context(), t).ConnURI())
		applyMigrations(t, db)
		exerciseCertificates(t, New(db))
	})
}

func exerciseCertificates(t *testing.T, st interface {
	store.Store
	driver.Catalog
}) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	registry, err := driver.New(
		driver.Demo{}, driver.Namespace{}, driver.KubernetesCredentials{},
		driver.Role{}, driver.RoleBinding{},
	)
	check(err)
	defer registry.Provisioners.Close()
	check(registry.Sync(ctx, st))
	svc := service.NewWithDrivers(st, nil, registry).WithSecrets(&secret.Fake{})
	user := func(role, name string) context.Context {
		u := auth.WithUser(ctx, auth.User{Subject: uuid.NewString(), Username: name, Roles: []string{role}})
		check(svc.EnsureProfile(u))
		return u
	}
	admin, prof := user("admin", "admin"), user("professor", "prof")
	alice, bob := user("student", "alice"), user("student", "bob")
	end := time.Now().UTC().Add(time.Hour)
	c, err := svc.CreateCourse(prof, course.CreateCourseInput{
		Code: "CS", Title: "Lab", Term: "Spring", AddDropDeadline: end,
	})
	check(err)
	check(svc.SetMyEnrollment(alice, c.ID, true, ""))
	check(svc.SetMyEnrollment(bob, c.ID, true, ""))

	// Echo back the CSR and sign it with a test key. The live test exercises
	// actual Kubernetes approval and authentication.
	ca, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	check(err)
	var issued atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Error("unexpected request", r.Method)
			return
		}
		var input struct {
			Metadata map[string]any
			Spec     struct {
				Request []byte   `json:"request"`
				Signer  string   `json:"signerName"`
				Usages  []string `json:"usages"`
				Seconds int      `json:"expirationSeconds"`
			}
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Spec.Seconds < 600 || input.Spec.Seconds > 3600 {
			t.Error("bad CSR")
			return
		}
		block, _ := pem.Decode(input.Spec.Request)
		if block == nil {
			t.Error("missing CSR")
			return
		}
		req, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil || req.CheckSignature() != nil || req.Subject.CommonName != "mcm:alice" ||
			len(req.Subject.Organization) != 0 {
			t.Error("unexpected request identity")
			return
		}
		leaf := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: req.Subject,
			NotBefore: time.Now().Add(-time.Minute), NotAfter: end.Add(-time.Minute),
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, req.PublicKey, ca)
		if err != nil {
			t.Error(err)
			return
		}
		issued.Add(1)
		input.Metadata["uid"] = "original"
		input.Metadata["resourceVersion"] = "1"
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{
			"metadata": input.Metadata, "spec": input.Spec,
			"status": map[string]any{
				"conditions":  []map[string]string{{"type": "Approved", "status": "True"}},
				"certificate": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			},
		})
	}))
	defer server.Close()
	roots := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	cfg, err := json.Marshal(map[string]any{
		"server": server.URL, "token": "test-provisioner-token", "certificateAuthority": string(roots),
		"approveClientCSRs": true,
	})
	check(err)
	target, err := svc.CreateProvisioner(admin, resource.ProvisionerInput{
		Name: "test", Type: driver.KubernetesType, Spec: cfg,
	})
	check(err)
	create := func() resource.ResourceSet {
		set, err := svc.CreateResourceSet(prof, c.ID, "", 3, target.ID, resource.OwnerTypeStudent, nil, nil, &end)
		check(err)
		return set
	}
	acquire := func(set resource.ResourceSet) resource.Grant {
		grant, err := svc.AcquireGrant(alice, c.ID, set.ID)
		check(err)
		for range 3 {
			check(svc.ProcessResource(ctx, grant.ID))
			item, err := st.GetResource(ctx, grant.ID)
			check(err)
			if bytes.Contains(item.Spec, []byte("PRIVATE")) || bytes.Contains(item.Status, []byte("PRIVATE")) {
				t.Fatal("private key in public grant")
			}
			if item.Phase == resource.Active {
				return grant
			}
			if _, err = svc.GrantSecrets(alice, c.ID, grant.ID); err == nil {
				t.Fatal("revealed incomplete credentials")
			}
			now := time.Now()
			item.NextAttempt = &now
			check(st.SaveProgress(ctx, item))
		}
		t.Fatal("never issued")
		return grant
	}
	set := create()
	grant := acquire(set)
	for _, who := range []context.Context{prof, bob} {
		if _, err := svc.GrantSecrets(who, c.ID, grant.ID); !errors.Is(err, course.ErrForbidden) {
			t.Fatal(err)
		}
	}
	list, err := svc.Grants(prof, c.ID)
	check(err)
	if len(list) != 1 || list[0].HasSecrets {
		t.Fatal("instructor offered personal secret")
	}
	first, err := svc.GrantSecrets(alice, c.ID, grant.ID)
	check(err)
	other, err := svc.GrantSecrets(admin, c.ID, grant.ID)
	check(err)
	if !bytes.Equal(first, other) || !bytes.Contains(first, []byte("PRIVATE KEY")) ||
		bytes.Contains(first, []byte("test-provisioner-token")) {
		t.Fatal("incorrect private output")
	}
	check(svc.ReleaseGrant(alice, c.ID, grant.ID, false))
	if _, err = svc.GrantSecrets(alice, c.ID, grant.ID); err == nil {
		t.Fatal("revealed releasing grant")
	}
	check(svc.ProcessResource(ctx, grant.ID))
	checkCache := func(setID, studentID int64, want bool) {
		ciphertext, err := st.CachedCertificate(ctx, setID, studentID)
		check(err)
		if (ciphertext != "") != want || bytes.Contains([]byte(ciphertext), []byte("PRIVATE")) {
			t.Fatal("incorrect cache")
		}
	}
	checkCache(set.ID, 1, true)
	checkCache(set.ID, 2, false)
	again := acquire(set)
	reused, err := svc.GrantSecrets(alice, c.ID, again.ID)
	check(err)
	if !bytes.Equal(first, reused) || issued.Load() != 1 {
		t.Fatal("cache miss")
	}
	another := create()
	checkCache(another.ID, 1, false)
	certificate := acquire(another)
	if issued.Load() != 2 {
		t.Fatal("reused across sets")
	}
	check(svc.ReleaseGrant(alice, c.ID, again.ID, false))
	check(svc.ProcessResource(ctx, again.ID))
	zero := 0
	check(svc.RemoveResourceSet(prof, c.ID, set.ID, resource.Removal{Expected: &zero}))
	checkCache(set.ID, 1, false)
	// Exercise both ownership paths using the same personal certificate.
	// Simulate successful Kubernetes object creation. The opt-in Minikube
	// test checks actual enforcement and revocation.
	const personal = resource.OwnerTypeStudent
	const shared = resource.OwnerTypeTeam
	const member = resource.OwnerTypeStudentInTeam
	rules := map[string]any{
		"name": "reader",
		"rules": []any{map[string]any{
			"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"list"},
		}},
	}
	activate := func(set resource.ResourceSet) resource.Resource {
		t.Helper()
		g, err := svc.AcquireGrant(alice, c.ID, set.ID)
		check(err)
		item, err := st.GetResource(ctx, g.ID)
		check(err)
		item.Status = []byte(`{"phase":"Applied","uid":"original"}`)
		item.Phase = resource.Active
		item.NextAttempt = nil
		check(st.SaveProgress(ctx, item))
		return item
	}
	otherTarget, err := svc.CreateProvisioner(admin, resource.ProvisionerInput{
		Name: "other", Type: driver.KubernetesType, Spec: cfg,
	})
	check(err)
	var parents, bindings []int64
	for _, owner := range []resource.ResourceOwnerType{personal, shared} {
		bindingOwner := personal
		if owner == shared {
			bindingOwner = member
			team, err := svc.CreateTeam(alice, course.CreateTeamInput{CourseID: c.ID, Name: "dragons"})
			check(err)
			_, err = svc.ChangeTeam(alice, c.ID, course.TeamChange{Action: "ready", TeamID: team.ID})
			check(err)
		}
		ns, err := svc.CreateResourceSet(prof, c.ID, "", 2, target.ID, owner, nil, nil, nil)
		check(err)
		dep := resource.Bindings{"namespace": ns.ID}
		if _, err = svc.CreateResourceSet(prof, c.ID, "", 4, otherTarget.ID, owner, rules, dep, nil); !errors.Is(err, resource.ErrDependency) {
			t.Fatal("cross-provisioner role", err)
		}
		role, err := svc.CreateResourceSet(prof, c.ID, "", 4, target.ID, owner, rules, dep, nil)
		check(err)
		deps := resource.Bindings{"role": role.ID, "credentials": another.ID}
		if owner == personal {
			if _, err = svc.CreateResourceSet(prof, c.ID, "", 5, target.ID, member, nil, deps, nil); !errors.Is(err, resource.ErrDependency) {
				t.Fatal("membership bound personal role", err)
			}
		}
		if _, err = svc.CreateResourceSet(prof, c.ID, "", 5, otherTarget.ID, bindingOwner, nil, deps, nil); !errors.Is(err, resource.ErrDependency) {
			t.Fatal("cross-provisioner rolebinding", err)
		}
		binding, err := svc.CreateResourceSet(prof, c.ID, "", 5, target.ID, bindingOwner, nil, deps, nil)
		check(err)
		n := activate(ns)
		r := activate(role)
		b := activate(binding)
		if b.Dependencies["role"] != r.ID || b.Dependencies["credentials"] != certificate.ID ||
			r.Dependencies["namespace"] != n.ID || !bytes.Contains(b.Spec, []byte("mcm:alice")) {
			t.Fatal("incorrect RBAC dependency resolution")
		}
		parents = append(parents, n.ID, r.ID)
		bindings = append(bindings, b.ID)
	}
	if err = svc.ReleaseGrant(alice, c.ID, certificate.ID, false); !errors.Is(err, resource.ErrDependents) {
		t.Fatal("released credentials still needed by bindings", err)
	}
	// The test signer issued a shorter lifetime than the set deadline.
	check(st.ExpireGrants(ctx, end.Add(-30*time.Second)))
	for _, id := range append(bindings, certificate.ID) {
		r, err := st.GetResource(ctx, id)
		check(err)
		if r.DesiredState != resource.Absent {
			t.Fatal("expired access retained", id)
		}
	}
	for _, id := range parents {
		r, err := st.GetResource(ctx, id)
		check(err)
		if r.DesiredState != resource.Present {
			t.Fatal("removed unrelated parent", id)
		}
	}
	checkCache(another.ID, 1, false)
}
