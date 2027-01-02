package http

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/internal/testsupport/secret"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestTeamWorkflow(t *testing.T) {
	st := memory.New()
	registry, err := driver.New(
		driver.Demo{}, driver.Namespace{}, driver.KubernetesCredentials{}, driver.Role{}, driver.RoleBinding{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = registry.Sync(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(st, nil, registry)
	mux, err := NewMux(nil, svc, AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(sub, method, path, body string, status int, want ...string) string {
		t.Helper()
		role := "student"
		if sub == "prof" || sub == "other" {
			role = "professor"
		}
		if sub == "admin" {
			role = "admin"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		u := auth.User{Subject: sub, Roles: []string{role, "student"}}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), u)))
		result := w.Body.String()
		if strings.HasSuffix(path, "/secrets") && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable credentials")
		}
		if w.Code != status || strings.Contains(result, "template rendering error") {
			t.Fatalf("%s %s %s: got %d want %d %.300s", sub, method, path, w.Code, status, result)
		}
		for _, part := range want {
			if !strings.Contains(result, part) {
				t.Fatalf("%s %s missing %s", sub, path, part)
			}
		}
		return result
	}
	const api = "/api/courses/1/teams"
	const ui = "/courses/1/teams"
	deadline := time.Now().UTC().Add(time.Hour)
	request("prof", "POST", "/courses", "code=CS1&title=Systems&term=Spring&max_team_size=2&add_drop_deadline="+deadline.Format(deadlineLayout), 302)
	const targets = "/api/provisioners"
	request("prof", "GET", "/provisioners", "", 403)
	request("admin", "GET", "/provisioners", "", 200, "Built-in", "New provisioner", "Check health")
	request("prof", "GET", targets, "", 403)
	request("alice", "POST", targets, `{"name":"lab","type":"demo"}`, 403)
	request("admin", "GET", "/api/provisioner-types", "", 200, "unhealthy", "null")
	request("admin", "POST", targets, `{"name":"lab","type":"null"}`, 409)
	request("admin", "DELETE", targets+"/0", "", 409)
	request("admin", "PUT", targets+"/0", `{"name":"lab"}`, 409)
	request("admin", "POST", targets+"/0/health", "", 200, "healthy")
	if err := st.WithProvisioner(t.Context(), 0, func() error {
		request("admin", "POST", targets+"/0/health", "", 409)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request("admin", "POST", targets, `{"name":"lab","type":"unknown"}`, 400)
	if body := request("admin", "POST", targets, `{"name":"lab","type":"demo","spec":{"password":"secret"}}`, 400); strings.Contains(body, "secret") {
		t.Fatal("leaked rejected spec")
	}
	request("admin", "POST", "/provisioners", "name=lab&type=demo&spec=%7B%7D", 303)
	request("admin", "POST", targets, `{"name":"lab","type":"demo"}`, 409)
	request("admin", "POST", targets+"/2/health", "", 200, "healthy")
	request("admin", "PUT", targets+"/2", `{"spec":{"unhealthy":true}}`, 204)
	request("admin", "GET", targets+"/2", "", 200, "unhealthy")
	request("admin", "POST", targets+"/2/health", "", 503)
	request("admin", "POST", "/provisioners/2/update", "name=lab&spec=%7B%7D", 303)
	request("admin", "POST", "/provisioners/2/health", "", 200, "is healthy")
	const choices = "/api/courses/1/provisioners?class_id=1"
	request("other", "GET", choices, "", 403)
	request("alice", "GET", choices, "", 403)
	if body := request("prof", "GET", choices, "", 200, "Null", "lab"); strings.Contains(body, "spec") {
		t.Fatal("leaked configuration")
	}
	request("prof", "GET", "/courses/1", "", 200,
		"Manage teams", "data-spec-editor", "YAML", "Certificate expiry (UTC, required)",
		`name="provisioner_id"`, "lab", "Role name and rules",
		"role · kubernetes-role v1 · Team", "role · kubernetes-role v1 · Student",
		"credentials · kubernetes-credentials v1 · Student",
	)
	request("prof", "POST", "/api/courses/1/team-sets", `{"class_id":1,"provisioner_id":99}`, 404)
	request("other", "GET", api, "", 403)
	request("alice", "GET", api, "", 403)
	for _, sub := range []string{"alice", "bob", "carol"} {
		request(sub, "PUT", "/api/me/courses/1", "", 204)
	}
	request("alice", "POST", api, `{"action":"create","name":"Red Team"}`, 400, "lowercase")
	request("alice", "POST", ui, "action=create&name=alpha", 303)
	request("alice", "POST", api, `{"action":"update","team_id":1,"min_team_size":2}`, 403)
	request("prof", "POST", api, `{"action":"update","team_id":1,"min_team_size":3}`, 400)
	request("prof", "POST", api, `{"action":"update","team_id":1}`, 400)
	request("prof", "POST", api, `{"action":"update","team_id":1,"max_team_size":1}`, 200, `"min_team_size":null`)
	if html := request("alice", "GET", ui, "", 200, "Members (1/1)"); strings.Contains(html, "Edit team size") || strings.Contains(html, "Invite student") {
		t.Fatal("student controls")
	}
	request("prof", "GET", ui, "", 200, "Edit team size", "Minimum 1 (course default)")
	request("admin", "POST", ui, "action=update&team_id=1&min_team_size=2&max_team_size=", 303)
	request("alice", "GET", ui, "", 200, "needs at least 2 members", "Maximum 2 (course default)")
	request("prof", "POST", api, `{"action":"update","team_id":1,"min_team_size":null}`, 200, `"max_team_size":null`)
	request("prof", "POST", api, `{"action":"rename","team_id":1,"name":"bad-"}`, 400, "lowercase")
	if strings.Contains(request(
		"alice", "GET", ui, "", 200, "CS1 · Systems",
		"Invite student", "Leave team", "alpha", "Student username",
	), "carol") {
		t.Fatal("student can see other roster names")
	}
	request("alice", "POST", ui, "action=invite&team_id=1&username=unknown", 200, "enrolled in this course")
	request("prof", "GET", ui, "", 200, `<option value="bob">`)
	request("alice", "POST", api, `{"action":"create","name":"beta"}`, 409)
	request("alice", "POST", api, `{"action":"invite","team_id":1,"student_id":42}`, 409)
	request("alice", "POST", api, `{"action":"invite","team_id":1,"student_id":2,"username":"bob"}`, 400)
	request("carol", "POST", api, `{"action":"invite","team_id":1,"username":"bob"}`, 403)
	request("alice", "POST", ui, "action=invite&team_id=1&username=bob", 303)
	request("alice", "GET", ui, "", 200, "Cancel invitation")
	request("alice", "POST", ui, "action=cancel&team_id=1&student_id=2", 303)
	request("bob", "POST", api, `{"action":"accept","team_id":1}`, 403)
	request("alice", "POST", ui, "action=invite&team_id=1&username=bob", 303)
	request("bob", "GET", ui, "", 200, "Accept", "Decline", "alpha")
	request("carol", "GET", api, "", 200, "[]")
	request("carol", "POST", api, `{"action":"accept","team_id":1,"student_id":2}`, 403)
	request("bob", "POST", ui, "action=decline&team_id=1", 303)
	request("bob", "GET", api, "", 200, "[]")
	request("alice", "POST", api, `{"action":"invite","team_id":1,"student_id":2}`, 200)
	request("bob", "POST", ui, "action=accept&team_id=1", 303)
	request("prof", "GET", ui, "", 200, "Members (2/2)", "bob", "Replacement student username", "Disband team")
	request("admin", "POST", api, `{"action":"add","team_id":1,"student_id":3}`, 409)
	request("alice", "POST", api, `{"action":"remove","team_id":1,"student_id":2}`, 403)
	request("prof", "PUT", "/api/courses/1", `{"max_team_size":1}`, 400)
	request("bob", "DELETE", "/api/me/courses/1", "", 204)
	request("bob", "PUT", "/api/me/courses/1", "", 204)
	request("bob", "GET", api, "", 200, "[]")
	request("alice", "POST", ui, "action=invite&team_id=1&username=bob", 303)
	request("prof", "PUT", "/api/courses/1", `{"add_drop_deadline":"2020-01-01T00:00:00Z","team_lock_date":"2020-02-01T00:00:00Z"}`, 200)
	request("bob", "POST", api, `{"action":"accept","team_id":1}`, 409)
	request("alice", "POST", api, `{"action":"leave","team_id":1}`, 409)
	request("prof", "POST", api, `{"action":"update","team_id":1,"max_team_size":3}`, 200, `"max_team_size":3`)
	request("admin", "POST", ui, "action=update&team_id=1&max_team_size=", 303)
	request("prof", "POST", ui, "action=add&team_id=1&username=bob", 303)
	request("admin", "POST", ui, "action=remove&team_id=1&student_id=2", 303)
	request("prof", "PUT", "/api/courses/1", `{"clear_team_lock":true}`, 200)
	request("alice", "POST", ui, "action=leave&team_id=1", 303)
	request("admin", "POST", ui, "action=disband&team_id=1", 303)
	request("prof", "GET", api, "", 200, "disbanded")
	request("prof", "POST", api, `{"action":"update","team_id":1,"min_team_size":2}`, 409)
	request("prof", "PUT", "/api/courses/1", `{"min_team_size":2,"team_formation_policy":"instructor"}`, 200)
	request("alice", "POST", api, `{"action":"create","name":"beta"}`, 403)
	request("prof", "POST", ui, "action=create&name=alpha", 303)
	request("prof", "POST", ui, "action=add&team_id=2&student_id=1", 303)
	request("prof", "POST", api, `{"action":"finalize","team_id":2}`, 409)
	request("prof", "POST", ui, "action=add&team_id=2&student_id=2", 303)
	request("prof", "POST", ui, "action=finalize&team_id=2", 303)
	request("prof", "GET", ui, "", 200, "finalized", "Unassigned students (1)")
	request("prof", "POST", api, `{"action":"remove","team_id":2,"student_id":2}`, 409)
	request("prof", "POST", ui, "action=replace&team_id=2&student_id=2&username=carol", 303)
	request("carol", "GET", api, "", 200, `"status":"finalized"`, `"members":[1,3]`)
	request("bob", "GET", api, "", 200, "[]")
	request("prof", "POST", api, `{"action":"reopen","team_id":2}`, 400)
	request("prof", "POST", ui, "action=disband&team_id=2", 303)
	request("prof", "PUT", "/api/courses/1", `{"team_formation_policy":"student","add_drop_deadline":"2099-01-01T00:00:00Z"}`, 200)
	request("alice", "POST", ui, "action=create&name=alpha", 303)
	request("alice", "POST", api, `{"action":"ready","team_id":3}`, 409)
	request("prof", "POST", ui, "action=add&team_id=3&student_id=2", 303)
	request("alice", "POST", ui, "action=ready&team_id=3", 303)
	request("alice", "GET", ui, "", 200, "Withdraw readiness")
	request("alice", "POST", ui, "action=unready&team_id=3", 303)
	request("alice", "POST", ui, "action=ready&team_id=3", 303)
	request("bob", "POST", ui, "action=leave&team_id=3", 303)
	request("prof", "POST", ui, "action=add&team_id=3&student_id=2", 303)
	request("bob", "POST", api, `{"action":"ready","team_id":3}`, 200, `"ready":[2]`, "forming")
	request("alice", "POST", api, `{"action":"ready","team_id":3}`, 200, "finalized")
	request("alice", "DELETE", "/api/me/courses/1", "", 409)
	request("alice", "POST", api, `{"action":"unready","team_id":3}`, 409)
	request("alice", "GET", ui, "", 200, "finalized", "No team resource sets configured")
	request("prof", "GET", "/courses/1", "", 200, "Create resource set", "demo v1")
	request("other", "POST", "/courses/1/team-sets", "class_id=1&limit=2", 403)
	request("prof", "POST", "/api/courses/1/team-sets", `{"class_id":1,"expires_at":"2000-01-01T00:00:00Z"}`, 409)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&limit=2&expires_at=bad", 400)
	request("prof", "POST", "/api/resource-spec/convert?format=yaml", `{"prefix":"lab"}`, 200, "prefix: lab")
	request("prof", "POST", "/api/resource-spec/convert", "prefix: lab", 200, `"prefix":"lab"`)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&spec=limit%3A+0", 400)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&name=Bad", 400)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&name=lab-one&spec=limit%3A+2&provisioner_id=2&expires_at=2099-01-01T00:00", 303)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&name=lab-one", 409)
	request("prof", "GET", "/api/manifests/courses/CS1", "", 200, "lab-one", `"limit":2`)
	const rename = "/api/courses/1/team-sets/1/name"
	request("alice", "PUT", rename, `{"name":"new-name"}`, 403)
	request("other", "PUT", rename, `{"name":"new-name"}`, 403)
	request("prof", "PUT", rename, `{"name":""}`, 400)
	request("prof", "PUT", rename, `{"name":"Bad"}`, 400)
	request("prof", "PUT", rename, `{"name":"renamed"}`, 204)
	request("prof", "GET", "/courses/1", "", 200, "renamed", "automatic if blank")
	request("prof", "POST", "/courses/1/team-sets/1/rename", "name=lab-one", 303)
	request("prof", "GET", "/api/manifests/schemas/Course", "", 200, "resource_sets", "apiVersion")
	request("prof", "GET", "/api/manifests/schemas/Provisioner", "", 200, "config")
	request("prof", "POST", "/api/manifests", `{"apiVersion":"mcm/v1alpha1","kind":"Course","spec":{"unexpected":1}}`, 400)
	request("prof", "GET", "/courses/1", "", 200, "Expires 01 Jan 2099")
	request("prof", "PUT", "/api/courses/1", `{"active":false}`, 200)
	for _, page := range []struct{ user, path string }{{"alice", ui}, {"prof", "/courses/1/resources"}} {
		body := request(page.user, "GET", page.path, "", 200, "New resource requests are closed")
		if strings.Contains(body, ">Acquire resource</button>") {
			t.Fatal("inactive course offered acquisition")
		}
	}
	request("alice", "POST", api, `{"action":"acquire","team_id":3,"set_id":1}`, 409, "inactive")
	request("prof", "PUT", "/api/courses/1", `{"active":true}`, 200)
	request("alice", "GET", ui, "", 200, "Acquire resource", "demo", "0/2 allocated")
	request("carol", "POST", api, `{"action":"acquire","team_id":3,"set_id":1}`, 403)
	request("prof", "POST", api, `{"action":"acquire","team_id":3,"set_id":1}`, 403)
	request("alice", "POST", ui, "action=acquire&team_id=3&set_id=1", 303)
	request("prof", "GET", ui, "", 200, "Resource #1", "Release")
	request("admin", "DELETE", "/api/courses/1", "", 409)
	request("prof", "POST", ui, "action=replace&team_id=3&student_id=2&username=carol", 303)
	request("carol", "GET", ui, "", 200, "Resource #1", "Acquire resource")
	request("bob", "GET", api, "", 200, "[]")
	request("prof", "POST", api, `{"action":"disband","team_id":3}`, 409)
	request("bob", "POST", api, `{"action":"release","team_id":3,"resource_id":1}`, 403)
	request("carol", "GET", ui, "", 200, "Confirm team release")
	request("carol", "POST", api, `{"action":"release","team_id":3,"resource_id":1,"cascade":true}`, 403)
	request("carol", "POST", ui, "action=release&team_id=3&resource_id=1", 303)
	if err := svc.ProcessResource(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	const remove = "/courses/1/team-sets/1/remove"
	const sets = "/api/courses/1/team-sets"
	request("alice", "POST", ui, "action=acquire&team_id=3&set_id=1", 303)
	request("prof", "GET", "/courses/1", "", 200, "Confirm removal", remove, `name="count" value="1"`)
	request("carol", "POST", ui, "action=acquire&team_id=3&set_id=1", 303)
	request("prof", "POST", remove, "confirm=remove&count=1", 200, "number of resources changed")
	request("prof", "POST", remove, "count=2", 400)
	request("alice", "DELETE", sets+"/1", "", 403)
	request("other", "DELETE", sets+"/1", "", 403)
	request("prof", "POST", remove, "confirm=remove&count=2", 303)
	request("admin", "DELETE", sets+"/1", "", 202)
	request("admin", "DELETE", targets+"/2", "", 409)
	request("prof", "GET", sets, "", 200, `"provisioner_id":2`)
	request("prof", "GET", "/courses/1", "", 200, "Removal in progress", "2 remaining")
	request("alice", "POST", api, `{"action":"acquire","team_id":3,"set_id":1}`, 409)
	if err := svc.ProcessResource(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	request("prof", "GET", "/courses/1", "", 200, "1 remaining")
	if page := request("alice", "GET", ui, "", 200, "Removal in progress"); strings.Contains(page, "Acquire resource") {
		t.Fatal("acquire offered during cleanup")
	}
	if err := svc.ProcessResource(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	request("prof", "GET", sets, "", 200, "[]")
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&limit=1", 303)
	request("admin", "DELETE", targets+"/2", "", 204)
	request("prof", "GET", sets, "", 200, `"provisioner_id":0`)
	request("admin", "DELETE", sets+"/2", "", 202)
	request("prof", "GET", sets, "", 200, "[]")
	request("prof", "DELETE", sets+"/2", "", 404)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&owner_type=Student&limit=1", 303)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&owner_type=Team&limit=1", 303)
	request("prof", "POST", "/courses/1/team-sets", "class_id=1&owner_type=StudentInTeam&limit=1&dependency.account=3&dependency.namespace=4", 303)
	request("prof", "GET", "/courses/1", "", 200, "Confirm cascading removal", "Requires account", `name="dependency.namespace"`)
	request("alice", "GET", ui, "", 200, "Student and membership resources", "Acquire and wait")
	request("alice", "POST", sets+"/5/acquire", "", 409)
	request("alice", "POST", "/courses/1/team-sets/3/acquire", "", 303)
	request("alice", "POST", sets+"/4/acquire", "", 201)
	for _, id := range []int64{4, 5} {
		if err := svc.ProcessResource(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	request("alice", "POST", "/courses/1/team-sets/5/acquire", "", 303)
	request("prof", "GET", ui, "", 200, "Release with dependents", "account → #4")
	request("alice", "DELETE", "/api/courses/1/grants/4?cascade=true", "", 403)
	page := request("alice", "GET", ui, "", 200, "Release dependent resources first", "/grants/6/release")
	if strings.Contains(page, "Release with dependents") || strings.Contains(page, "/grants/4/release") {
		t.Fatal("student offered blocked release")
	}
	request("carol", "DELETE", "/api/courses/1/grants/6", "", 403)
	request("alice", "DELETE", "/api/courses/1/grants/4", "", 409)
	request("alice", "POST", "/courses/1/grants/6/release", "", 303)
	request("alice", "POST", sets+"/5/acquire", "", 409)
	if err := svc.ProcessResource(t.Context(), 6); err != nil {
		t.Fatal(err)
	}
	request("alice", "GET", ui, "", 200, "/grants/4/release", "/team-sets/5/acquire")
	request("alice", "POST", "/courses/1/team-sets/5/acquire", "", 303)
	request("prof", "DELETE", sets+"/3", "", 409)
	const cascade = "/courses/1/team-sets/3/remove"
	request("prof", "POST", cascade, "confirm=remove&cascade=yes&count=2&sets=%5B3%5D", 200, "Review the set")
	request("prof", "POST", cascade, "confirm=remove&cascade=yes&count=2&sets=%5B3+5%5D", 303)
	for _, id := range []int64{7, 4} {
		if err := svc.ProcessResource(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	request("prof", "DELETE", sets+"/4", "", 202)
	if err := svc.ProcessResource(t.Context(), 5); err != nil {
		t.Fatal(err)
	}
	request("prof", "GET", sets, "", 200, "[]")
	const inventory = "/courses/1/resources"
	request("prof", "GET", "/courses/1", "", 200, "Manage resources", inventory)
	request("prof", "GET", inventory, "", 200, "No resources have been acquired yet")
	request("alice", "GET", inventory, "", 403)
	request("other", "GET", inventory, "", 403)
	request("prof", "POST", sets, `{"class_id":1,"owner_type":"Student","spec":{"credential":true}}`, 503)
	svc.WithSecrets(&secret.Fake{})
	request("prof", "POST", sets, `{"class_id":1,"owner_type":"Student","spec":{"credential":true}}`, 201)
	request("alice", "POST", sets+"/6/acquire", `{"username":"carol"}`, 403)
	request("other", "POST", sets+"/6/acquire", `{"username":"alice"}`, 403)
	request("prof", "POST", sets+"/6/acquire", `{"username":"unknown"}`, 409)
	request("admin", "POST", sets+"/6/acquire", `{"username":"alice","owner_id":2}`, 400)
	request("admin", "POST", sets+"/6/acquire", `{"username":"ALICE"}`, 201, `"owner_id":1`)
	request("other", "POST", inventory, "action=release&id=8", 403)
	request("alice", "POST", inventory, "action=acquire&id=6&username=carol", 403)
	request("prof", "POST", inventory, "action=acquire&id=6&username=carol", 303)
	request("prof", "POST", inventory, "action=acquire&id=6&username=carol", 200, "resource limit")
	if err := svc.ProcessResource(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	const reveal = "/api/courses/1/grants/8/secrets"
	for _, actor := range []string{"alice", "admin", "prof"} {
		request(actor, "POST", reveal, "", 200, "password")
	}
	request("alice", "POST", "/courses/1/grants/8/secrets", "", 200, "Private credentials")
	request("carol", "POST", reveal, "", 403)
	request("other", "POST", reveal, "", 403)
	request("alice", "POST", "/api/courses/2/grants/8/secrets", "", 403)
	if body := request("alice", "GET", "/api/courses/1/grants", "", 200, "has_secrets"); strings.Contains(body, "password") || strings.Contains(body, "test:") {
		t.Fatal("grant response leaked secrets")
	}
	sorted := request("admin", "GET", inventory+"?sort=owner&dir=asc", "", 200, `id="grant-8"`, `id="grant-9"`, "Confirm release", `aria-sort="ascending"`)
	if strings.Index(sorted, `id="grant-8"`) > strings.Index(sorted, `id="grant-9"`) {
		t.Fatal("owner sort")
	}
	filtered := request("prof", "GET", inventory+"?q=ALIce&owner=Student&phase=active&set=6", "", 200, `id="grant-8"`, "1 matching grants")
	if strings.Contains(filtered, `id="grant-9"`) {
		t.Fatal("filters ignored")
	}
	request("prof", "GET", inventory+"?q=alice&phase=failed", "", 200, "No grants match")
	const bulk = "/api/courses/1/grants/release-all"
	plan := resource.ReleaseSnapshot(1, []int64{8, 9})
	if !strings.Contains(filtered, plan.Snapshot) || !strings.Contains(filtered, "2 grants") {
		t.Fatal("filtered preview excluded grants")
	}
	request("alice", "GET", bulk, "", 403)
	request("prof", "GET", bulk, "", 200, plan.Snapshot)
	request("prof", "POST", bulk, `{"confirm":false}`, 400)
	request("prof", "POST", inventory, "action=release-all", 400)
	request("prof", "POST", inventory, "action=release&id=8", 303)
	request("admin", "POST", reveal, "", 404)
	body := `{"confirm":true,"count":2,"snapshot":"` + plan.Snapshot + `"}`
	request("other", "POST", bulk, body, 403)
	request("prof", "POST", bulk, body, 409)
	request("prof", "POST", inventory, "action=release-all&confirm=release-all&count=2&snapshot="+plan.Snapshot, 200, "course grants changed")
	request("prof", "POST", inventory, "action=release-all&confirm=release-all&count=1&snapshot="+resource.ReleaseSnapshot(1, []int64{9}).Snapshot, 303)
	request("prof", "GET", bulk, "", 200, `"count":0`)
	request("admin", "DELETE", "/api/courses/1/grants/9", "", 202)
	for _, id := range []int64{8, 9} {
		if err := svc.ProcessResource(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	request("prof", "POST", ui, "action=disband&team_id=3", 303)

}
