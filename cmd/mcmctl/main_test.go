package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/auth/devel"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/internal/testsupport/secret"
	api "github.com/vsamtuc/mcm/internal/transport/http"
	"github.com/vsamtuc/mcm/pkg/application"
)

// Run real CLI commands through the HTTP boundary and the application policy.
func TestWorkflow(t *testing.T) {
	st := memory.New()
	registry, err := driver.New(driver.Demo{})
	if err != nil {
		t.Fatal(err)
	}
	if err = registry.Sync(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(st, nil, registry).WithSecrets(&secret.Fake{})
	mux, err := api.NewMux(nil, svc, api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(devel.New(devel.Config{}).Wrap(mux))
	defer server.Close()
	t.Setenv("MCM_COURSE", "CS1")
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_TOKEN", "")
	call := func(role, command, want string) {
		t.Helper()
		t.Setenv("MCM_DEV_USER", "sub="+role+"&username="+role+"&roles="+role)
		var out bytes.Buffer
		err := run(t.Context(), strings.Fields(command), &out, io.Discard)
		if strings.HasPrefix(want, "error:") {
			if err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(want, "error:")) {
				t.Fatalf("%s: got %v, want %s", command, err, want)
			}
			return
		}
		if err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("%s: %v %q want %q", command, err, out.String(), want)
		}
		if strings.HasPrefix(command, "--json") && !json.Valid(out.Bytes()) {
			t.Fatal("invalid JSON")
		}
	}
	deadline := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	call("admin", "health", "OK")
	call("professor", "course create --code CS1 --title Intro --term Fall", "error:--deadline")
	call("professor", "course create --code CS1 --title Intro --term Fall --deadline "+deadline, "primary")
	call("professor", "--json dashboard", `"academic_id":1`)
	call("professor", "course mine", "CS1")
	call("admin", "--json course mine", `[{`)
	call("admin", "course mine", "CS1")
	call("professor", "course available", "error:requires student access")
	call("student", "--json course mine", "[]")
	call("professor", "course update --title Systems", "Systems")
	call("professor", "course get", "CS1")
	call("professor", "instructor add 2 assistant", "assistant")
	call("professor,student", "--json course mine", "[]")
	call("professor", "instructor remove 2", "primary")
	call("professor", "instructor add 2 primary", "primary")
	call("professor,student", "course mine", "CS1")
	call("student", "course list", "Systems")
	call("student", "course available", "CS1")
	call("student", "enroll", "OK")
	call("student", "--json course available", "[]")
	call("student", "course mine", "CS1")
	call("student", "dashboard", "CS1")
	call("student", "roster list", "error:403")
	call("professor", "roster list", "student")
	call("professor", "course update --team-policy approval --min-team-size 1 --max-team-size 2 --team-lock 2099-12-01T00:00:00Z", "2099-12-01")
	call("student", "team get", "error:not a member")
	call("student", "team create alpha", "alpha")
	call("student", "team get 1", "alpha")
	call("student", "team update alpha --max-size 3", "error:403")
	call("professor", "--json team update alpha --min-size 2 --max-size 3", `"max_team_size":3`)
	call("professor", "--json team update 1 --clear-min-size", `"max_team_size":3`)
	call("student", "team get", "1 (course)")
	call("admin", "team update alpha --clear-max-size", "2 (course)")
	call("professor", "team update alpha --min-size 0", "error:positive integer")
	call("professor", "team update alpha --clear-min-size --min-size 2", "error:only once")
	call("student", "team list", "alpha")
	call("student", "team invite 2", "error:409")
	call("professor", "team rename alpha beta", "beta")
	call("professor", "team remove beta student", "beta")
	call("professor", "team add 1 1", "beta")
	call("student", "team leave", "beta")
	call("professor", "team add 1 1", "forming")
	call("student", "team ready beta", "pending")
	call("professor", "team list --status pending", "beta")
	call("professor", "--json roster list --unassigned", "[]")
	call("professor", "team get 1", "pending")
	call("professor", "team reject beta", "forming")
	call("student", "team ready", "pending")
	call("professor", "team approve BETA", "finalized")
	call("professor", "resource classes", "demo")
	call("professor", "provisioner list", "error:403")
	call("admin", "provisioner types", "unhealthy")
	call("admin", "provisioner health 0", "Healthy true")
	call("admin", "provisioner create demo lab", "Created provisioner 2")
	call("admin", "provisioner update 2 --name cluster", "OK")
	call("admin", "provisioner get 2", "cluster")
	call("professor", "resource provisioners 1", "cluster")
	call("professor", "resource schema 1 set", "Generated name prefix")
	file := t.TempDir() + "/seed.json"
	if err := os.WriteFile(file, []byte(`{"prefix":"lab","credential":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	call("student", "resource create-set 1", "error:403")
	call("professor", "resource create-set 1 --provisioner 2 --spec "+file, "Created resource set 1")
	call("student", "--json resource sets", `"limit":1`)
	call("student", "team acquire 1", "Resource 1 · pending")
	if err := svc.ProcessResource(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	call("student", "team get", "Resource 1 · active")
	call("student", "resource schema 1 secrets", "password")
	call("student", "resource secrets 1", "password")
	call("student", "team acquire 1", "error:409")
	call("student", "team release 1 --yes", "deleting")
	if err := svc.ProcessResource(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	call("student", "team acquire beta 1", "Resource 2 · pending")
	if err := svc.ProcessResource(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	call("student", "team get", "Resource 2 · active")
	call("professor", "resource remove-set 1", "error:use resource remove-set")
	call("student", "resource remove-set 1 --yes", "error:403")
	call("professor", "resource remove-set 1 --yes", "OK")
	call("professor", "resource sets", "removing")
	call("admin", "provisioner remove 2 --yes", "error:409")
	call("student", "team acquire 1", "error:409")
	if err := svc.ProcessResource(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	call("professor", "--json resource sets", "[]")
	call("admin", "provisioner remove 2 --yes", "OK")
	call("student", "team leave", "error:409")
	call("professor", "resource create-set 1 --expires-at bad", "error:expected --expires-at")
	call("professor", "resource create-set 1 --owner student --expires-at 2099-01-01T00:00:00Z", "Created resource set 2")
	call("student", "resource sets", "2099-01-01T00:00:00Z")
	call("professor", "resource create-set 1 --owner team", "Created resource set 3 · demo-2")
	call("professor", "resource rename-set 3 shared-lab", "OK")
	call("student", "--json resource sets", `"set_name":"shared-lab"`)
	call("professor", "resource create-set 1 --owner student-in-team --depends account=2 --depends namespace=3", "Created resource set 4")
	call("student", "resource acquire 4", "error:409")
	call("student", "resource acquire 2 --for student", "error:403")
	call("professor", "resource acquire 4 --for student", "error:409")
	call("admin", "resource acquire 2 --for nobody", "error:409")
	for _, id := range []int64{3, 4, 5} {
		call("professor", fmt.Sprintf("resource acquire %d --for student", id-1), "pending")
		if err := svc.ProcessResource(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	call("student", "--json resource grants", `"account":3`)
	call("student", "resource release 3 --yes", "error:409")
	call("professor", "resource release 3 --cascade --yes", "OK")
	for _, id := range []int64{5, 3} {
		if err := svc.ProcessResource(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	call("professor", "resource remove-set 3 --yes", "error:409")
	call("professor", "resource remove-set 3 --cascade --yes", "OK")
	if err := svc.ProcessResource(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	call("admin", "team disband beta --yes", "disbanded")
	call("admin", "--json team list", "disbanded")
	call("student", "--json team list", "[]")
	call("student", "resource acquire 2", "pending")
	call("professor", "course deactivate", "inactive")
	call("student", "resource release-all --yes", "error:403")
	call("professor", "resource release-all", "teams · 1.")
	call("admin", "--json resource release-all", `"count":1`)
	call("professor", "resource release-all --yes", "OK")
	call("professor", "resource release-all", "teams · 0.")
	if err := svc.ProcessResource(t.Context(), 6); err != nil {
		t.Fatal(err)
	}
	call("student", "resource sets", "inactive")
	call("student", "resource acquire 2", "error:409")
	call("professor", "resource acquire 2 --for student", "error:409")
	call("student", "withdraw", "error:409")
	call("professor", "course activate", "active")
	call("student", "withdraw", "OK")
	call("professor", "roster add 1", "OK")
	call("admin", "roster remove 1", "OK")
	call("admin", "course delete", "error:--yes")
	call("professor", "course delete --yes", "error:403")
	call("admin", "--json course delete --yes", `"ok":true`)
	call("student", "--json course list", "[]")
}

type directory struct{ grant bool }

const userID = "67dc2509-5b13-44d1-bb1e-fe0a085c93fe"

func (d *directory) Lookup(ctx context.Context, actor, name string) (application.DirectoryUser, error) {
	return application.DirectoryUser{ID: userID, Username: name, Roles: []string{"student"}}, nil
}
func (d *directory) SetRole(ctx context.Context, actor, id, role string, grant bool) error {
	if id != userID || role != "professor" {
		return fmt.Errorf("unexpected role or target")
	}
	d.grant = grant
	return nil
}

func TestDirectory(t *testing.T) {
	d := &directory{}
	mux, err := api.NewMux(nil, service.NewWithDirectory(memory.New(), d), api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(devel.New(devel.Config{}).Wrap(mux))
	defer server.Close()
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_TOKEN", "")
	t.Setenv("MCM_DEV_USER", "sub=0480784a-39ba-439d-8a03-ad86ec429acc&roles=admin")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"user", "get", "a+b"}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "a+b") {
		t.Fatalf("%v %q", err, out.String())
	}
	for _, op := range []string{"grant", "revoke"} {
		if err := run(t.Context(), []string{"user", op, userID, "professor"}, &out, io.Discard); err != nil || d.grant != (op == "grant") {
			t.Fatalf("%s: %v", op, err)
		}
	}
}

func TestBearerAndRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing bearer token")
		}
		if r.URL.Path != "/api/me" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		http.Redirect(w, r, "/other", 307)
	}))
	defer srv.Close()
	t.Setenv("MCM_TOKEN", "test")
	t.Setenv("MCM_DEV_USER", "")
	t.Setenv("MCM_URL", srv.URL)
	err := run(t.Context(), []string{"dashboard"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("redirect: %v", err)
	}
}

func TestVersion(t *testing.T) {
	t.Setenv("MCM_URL", "invalid")
	t.Setenv("MCM_TOKEN", "unused")
	t.Setenv("MCM_DEV_USER", "unused")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--version"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	local := strings.TrimSpace(out.String())
	if local == "" {
		t.Fatal("empty CLI version")
	}

	mux, err := api.NewMux(nil, service.New(memory.New()), api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-MCM-Dev-User") != "" {
			t.Error("version request sent credentials")
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	t.Setenv("MCM_URL", server.URL)
	for _, command := range []string{"--json version", "--json version --server"} {
		out.Reset()
		if err := run(t.Context(), strings.Fields(command), &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		var info map[string]string
		if err := json.Unmarshal(out.Bytes(), &info); err != nil || info["version"] != local {
			t.Errorf("%s returned %q, want version %q", command, out.String(), local)
		}
	}
}

func TestManifestCLI(t *testing.T) {
	st := memory.New()
	registry, err := driver.New(driver.Demo{})
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Provisioners.Close()
	if err = registry.Sync(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(st, nil, registry).WithSecrets(&secret.Fake{})
	mux, err := api.NewMux(nil, svc, api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(devel.New(devel.Config{}).Wrap(mux))
	defer server.Close()
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_TOKEN", "")
	path := t.TempDir() + "/manifest.yaml"
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(role, command string, success bool) string {
		t.Helper()
		t.Setenv("MCM_DEV_USER", "sub="+role+"&username="+role+"&roles="+role)
		var out bytes.Buffer
		err := run(t.Context(), strings.Fields(command), &out, io.Discard)
		if (err == nil) != success {
			t.Fatalf("%s %s: %v %s", role, command, err, out.String())
		}
		return out.String()
	}
	write(`apiVersion: mcm/v1alpha1
kind: Provisioner
spec:
  name: remote
  type: kubernetes
  config:
    server: https://example.com
    token: confidential
`)
	call("professor", "import "+path, false)
	call("admin", "import "+path, true)
	call("professor", "provisioner export remote", false)
	export := call("admin", "provisioner export remote", true)
	if strings.Contains(export, "confidential") || !strings.Contains(export, "https://example.com") {
		t.Fatal("unexpected provisioner export")
	}
	write(`apiVersion: mcm/v1alpha1
kind: Course
spec:
  code: CS1
  title: Systems
  term: Spring
  add_drop_deadline: 2035-02-01T10:00:00Z
  resource_sets:
    lab:
      class: demo
      version: v1
      owner_type: Team
`)
	call("professor", "import "+path, true)
	call("professor", "import "+path, false)
	yaml := call("professor", "--course CS1 course export", true)
	if !strings.Contains(yaml, "lab:") {
		t.Fatal(yaml)
	}
	js := call("professor", "--json --course CS1 course export", true)
	if !json.Valid([]byte(js)) {
		t.Fatal(js)
	}
	write(strings.Replace(js, "CS1", "CS2", 1))
	call("professor", "import "+path, true)
	write("prefix: lab\nlimit: 1")
	call("professor", "--course CS2 resource create-set 1 --name extra --spec "+path, true)
	call("admin", "import ../../examples/provisioner.yaml", true)
	call("professor", "import ../../examples/course.yaml", true)
	example := call("professor", "--course LAB2030 course export", true)
	if !strings.Contains(example, "account: login") || !strings.Contains(example, "namespace: shared") {
		t.Fatalf("missing dependencies in %s", example)
	}
	write(strings.Replace(example, "LAB2030", "LAB2031", 1))
	call("professor", "import "+path, true)
}

func TestTeamInvitationByUsername(t *testing.T) {
	mux, err := api.NewMux(nil, service.New(memory.New()), api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(devel.New(devel.Config{}).Wrap(mux))
	defer server.Close()
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_TOKEN", "")
	t.Setenv("MCM_COURSE", "CS1")
	t.Setenv("MCM_DEV_USER", "sub=prof&username=prof&roles=professor")
	invokeCLI(t, "course", "create", "--code", "CS1", "--title", "Lab", "--term", "Spring", "--deadline", "2099-01-01T00:00:00Z", "--max-team-size", "3")
	student := func(name string) { t.Setenv("MCM_DEV_USER", "sub="+name+"&username="+name+"&roles=student") }
	student("student3")
	invokeCLI(t, "enroll")
	invokeCLI(t, "team", "create", "alpha")
	expectCLIError(t, "team invite student4", "enrolled in this course")
	student("student4")
	invokeCLI(t, "enroll")
	student("student3")
	invokeCLI(t, "team", "invite", "student4")
	if got := invokeCLI(t, "team", "invitations", "list"); !strings.Contains(got, "student4") || !strings.Contains(got, "alpha") {
		t.Fatal(got)
	}
	if got := invokeCLI(t, "--json", "team", "invitations", "mine"); got != "[]" {
		t.Fatal(got)
	}
	t.Setenv("MCM_DEV_USER", "sub=prof&username=prof&roles=professor,student")
	expectCLIError(t, "team invitations list", "specify a team name or ID")
	expectCLIError(t, "team invitations mine", "403")
	if got := invokeCLI(t, "--json", "team", "invitations", "list", "alpha"); !strings.Contains(got, `"username":"student4"`) {
		t.Fatal(got)
	}
	student("student4")
	expectCLIError(t, "team invitations list 1", "404")
	expectCLIError(t, "team invitations mine 1", "use team invitations")
	if got := invokeCLI(t, "team", "invitations", "mine"); !strings.Contains(got, "alpha") {
		t.Fatal(got)
	}
	if !strings.Contains(invokeCLI(t, "team", "list"), "alpha") {
		t.Fatal("missing invitation")
	}
	student("student3")
	invokeCLI(t, "team", "cancel", "alpha", "student4")
	if got := invokeCLI(t, "team", "invitations", "list"); got != "No pending invitations." {
		t.Fatal(got)
	}
	invokeCLI(t, "team", "invite", "alpha", "student4")
	student("student4")
	invokeCLI(t, "team", "accept", "alpha")
	if got := invokeCLI(t, "--json", "team", "invitations", "mine"); got != "[]" {
		t.Fatal(got)
	}
	if !strings.Contains(invokeCLI(t, "team", "get"), "alpha") {
		t.Fatal("wrong team")
	}
	expectCLIError(t, "roster add student3", "403")
	student("123")
	invokeCLI(t, "dashboard")
	t.Setenv("MCM_DEV_USER", "sub=prof&username=prof&roles=professor")
	expectCLIError(t, "roster add unknown", "unique student username")
	expectCLIError(t, "team finalize unknown", "team not found")
	expectCLIError(t, "team add alpha unknown", "enrolled in this course")
	invokeCLI(t, "roster", "add", "@123")
	invokeCLI(t, "team", "replace", "alpha", "student4", "@123")
	invokeCLI(t, "team", "replace", "alpha", "3", "student4")
	invokeCLI(t, "team", "add", "alpha", "@123")
	invokeCLI(t, "team", "remove", "alpha", "@123")
	invokeCLI(t, "roster", "remove", "@123")
	invokeCLI(t, "team", "finalize", "alpha")
	if got := invokeCLI(t, "team", "get", "ALPHA"); !strings.Contains(got, "finalized") {
		t.Fatal(got)
	}
}
