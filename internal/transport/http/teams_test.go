package http

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestTeamWorkflow(t *testing.T) {
	st := memory.New()
	mux, err := NewMux(nil, service.New(st), AuthConfig{DevMode: true})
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
	request("prof", "GET", "/courses/1", "", 200, "Manage teams")
	request("other", "GET", api, "", 403)
	request("alice", "GET", api, "", 403)
	for _, sub := range []string{"alice", "bob", "carol"} {
		request(sub, "PUT", "/api/me/courses/1", "", 204)
	}
	request("alice", "POST", ui, "action=create&name=Alpha", 303)
	if strings.Contains(request("alice", "GET", ui, "", 200, "Invite student", "Leave team", "Alpha", "Student username"), "carol") {
		t.Fatal("student can see other roster names")
	}
	request("alice", "POST", ui, "action=invite&team_id=1&username=unknown", 200, "enrolled in this course")
	request("prof", "GET", ui, "", 200, `<option value="bob">`)
	request("alice", "POST", api, `{"action":"create","name":"Beta"}`, 409)
	request("alice", "POST", api, `{"action":"invite","team_id":1,"student_id":42}`, 409)
	request("alice", "POST", ui, "action=invite&team_id=1&username=bob", 303)
	request("alice", "GET", ui, "", 200, "Cancel invitation")
	request("alice", "POST", ui, "action=cancel&team_id=1&student_id=2", 303)
	request("bob", "POST", api, `{"action":"accept","team_id":1}`, 403)
	request("alice", "POST", ui, "action=invite&team_id=1&username=bob", 303)
	request("bob", "GET", ui, "", 200, "Accept", "Decline", "Alpha")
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
	request("prof", "POST", ui, "action=add&team_id=1&username=bob", 303)
	request("admin", "POST", ui, "action=remove&team_id=1&student_id=2", 303)
	request("prof", "PUT", "/api/courses/1", `{"clear_team_lock":true}`, 200)
	request("alice", "POST", ui, "action=leave&team_id=1", 303)
	request("admin", "POST", ui, "action=disband&team_id=1", 303)
	request("prof", "GET", api, "", 200, "disbanded")
	request("prof", "PUT", "/api/courses/1", `{"min_team_size":2,"team_formation_policy":"instructor"}`, 200)
	request("alice", "POST", api, `{"action":"create","name":"Beta"}`, 403)
	request("prof", "POST", ui, "action=create&name=Alpha", 303)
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
	request("alice", "POST", ui, "action=create&name=Alpha", 303)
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
	class, err := st.CreateResourceClass(t.Context(), resource.ResourceClass{Name: "Lab"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateResourceSet(t.Context(), resource.ResourceSet{ResourceClassID: class.ID, OwnerType: resource.OwnerTypeTeam, CourseID: 1}); err != nil {
		t.Fatal(err)
	}
	request("alice", "GET", ui, "", 200, "Acquire resource", "Lab")
	request("carol", "POST", api, `{"action":"acquire","team_id":3,"set_id":1}`, 403)
	request("prof", "POST", api, `{"action":"acquire","team_id":3,"set_id":1}`, 403)
	request("alice", "POST", ui, "action=acquire&team_id=3&set_id=1", 303)
	request("prof", "GET", ui, "", 200, "Resource #1", "Release")
	request("admin", "DELETE", "/api/courses/1", "", 409)
	request("prof", "POST", ui, "action=replace&team_id=3&student_id=2&username=carol", 303)
	request("carol", "GET", ui, "", 200, "Resource #1", "Acquire resource")
	request("bob", "GET", api, "", 200, "[]")
	request("prof", "POST", api, `{"action":"disband","team_id":3}`, 409)
	request("prof", "POST", ui, "action=release&team_id=3&resource_id=1", 303)
	request("prof", "POST", ui, "action=disband&team_id=3", 303)

}
