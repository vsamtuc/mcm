package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	delegation "github.com/vsamtuc/mcm/internal/auth"
	"github.com/vsamtuc/mcm/internal/auth/keycloak"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
)

const actorID = "0480784a-39ba-439d-8a03-ad86ec429acc"
const targetID = "67dc2509-5b13-44d1-bb1e-fe0a085c93fe"

func roleRequest(t *testing.T, mux http.Handler, role, method, path string, want int) string {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	if role != "" {
		r = r.WithContext(auth.WithUser(delegation.WithAccessToken(context.Background(), actorID, "verified-admin-token"), auth.User{Subject: actorID, Roles: []string{role}}))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, want)
	}
	return w.Body.String()
}

func TestRolePolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Keycloak request %s", r.URL.Path)
		w.WriteHeader(500)
	}))
	defer server.Close()
	directory, err := keycloak.New(server.URL+"/realms/mcm", "")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerRoleRoutes(mux, service.NewWithDirectory(memory.New(), directory))
	base := "/api/users/" + targetID + "/roles/"
	for _, tc := range []struct {
		role, method, path string
		want               int
	}{
		{"", "PUT", base + "admin", 401},
		{"student", "PUT", base + "professor", 403},
		{"professor", "DELETE", base + "admin", 403},
		{"student", "GET", "/api/users?username=alex", 403},
		{"admin", "GET", "/api/users", 400},
		{"admin", "PUT", base + "manage-users", 400},
		{"admin", "PUT", "/api/users/invalid/roles/admin", 400},
		{"admin", "DELETE", base + "student", 409},
		{"admin", "DELETE", "/api/users/" + actorID + "/roles/admin", 409},
	} {
		roleRequest(t, mux, tc.role, tc.method, tc.path, tc.want)
	}
	r := httptest.NewRequest("PUT", base+"professor", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross origin request: %d", w.Code)
	}
	disabled := http.NewServeMux()
	registerRoleRoutes(disabled, service.New(memory.New()))
	roleRequest(t, disabled, "admin", "PUT", base+"professor", 503)
}

func TestRoleAPIWithDirectory(t *testing.T) {
	const root = "/auth/admin/realms/mcm/users"
	const user = root + "/" + targetID
	const roles = user + "/role-mappings/realm"
	const base = "/api/users/" + targetID + "/roles/"
	type mapping struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var mu sync.Mutex
	direct := []mapping{{"other", "unrelated"}}
	admin := true
	inherited := []mapping{{"s", "student"}}
	serviceAccount := false
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		send := func(value any) {
			if err := json.NewEncoder(w).Encode(value); err != nil {
				t.Error(err)
			}
		}
		if r.Header.Get("Authorization") != "Bearer verified-admin-token" {
			t.Error("wrong delegated access token")
		}
		account := map[string]string{"id": targetID, "username": "alex+tag"}
		if serviceAccount {
			account["serviceAccountClientId"] = "internal"
		}
		switch r.URL.Path {
		case root + "/" + actorID + "/role-mappings/realm/composite":
			if admin {
				send([]mapping{{"a", "admin"}})
			} else {
				send([]mapping{})
			}
		case root:
			if r.URL.Query().Get("exact") != "true" {
				t.Error("expected exact lookup")
			}
			switch r.URL.Query().Get("username") {
			case "alex+tag":
				send([]any{account})
			case "missing":
				send([]any{})
			default:
				http.Error(w, "sensitive upstream message", 500)
			}
		case user:
			send(account)
		case roles + "/composite":
			send(append(slices.Clone(direct), inherited...))
		case roles + "/available":
			send([]any{mapping{"p", "professor"}, map[string]any{"id": "a", "name": "admin", "composite": true}, mapping{"s", "student"}})
		case roles:
			if r.Method == "GET" {
				send(direct)
				return
			}
			var body []mapping
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 {
				t.Errorf("bad mapping request %v", err)
				w.WriteHeader(400)
				return
			}
			if r.Method == "POST" {
				direct = append(direct, body[0])
			} else if r.Method == "DELETE" {
				direct = slices.DeleteFunc(direct, func(m mapping) bool { return m == body[0] })
			} else {
				t.Errorf("unexpected method %s", r.Method)
			}
			writes++
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	directory, err := keycloak.New(server.URL+"/auth/realms/mcm", "")
	if err != nil {
		t.Fatal(err)
	}
	mux, err := NewMux(func() bool { return true }, service.NewWithDirectory(memory.New(), directory), AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, status int) string {
		return roleRequest(t, mux, "admin", method, path, status)
	}
	call("GET", "/api/users?username=missing", 404)
	if strings.Contains(call("GET", "/api/users?username=bad", 502), "sensitive") {
		t.Fatal("upstream details exposed")
	}
	for _, role := range []string{"student", "professor", "admin", "professor"} {
		call("PUT", base+role, 204)
	}
	for range 2 {
		call("DELETE", base+"professor", 204)
	}
	var got application.DirectoryUser
	if err := json.Unmarshal([]byte(call("GET", "/api/users?username=alex%2Btag", 200)), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != targetID || !slices.Equal(got.Roles, []string{"admin", "student"}) || !slices.Equal(got.DirectRoles, []string{"admin"}) {
		t.Fatalf("unexpected user %+v", got)
	}
	call("DELETE", base+"admin", 204)
	mu.Lock()
	inherited = []mapping{{"p", "professor"}}
	mu.Unlock()
	call("DELETE", base+"professor", 409)
	call("PUT", base+"student", 204)
	mu.Lock()
	serviceAccount = true
	mu.Unlock()
	call("PUT", base+"admin", 404)
	call("GET", "/api/users?username=alex%2Btag", 404)
	mu.Lock()
	admin = false
	mu.Unlock()
	call("PUT", base+"professor", 403)
	mu.Lock()
	defer mu.Unlock()
	if writes != 5 || !slices.Equal(direct, []mapping{{"other", "unrelated"}, {"s", "student"}}) {
		t.Errorf("writes %d, roles %v", writes, direct)
	}
}

func TestRoleDirectoryRequiresMatchingAccessToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("credentials from another subject must never be forwarded")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	directory, err := keycloak.New(server.URL+"/realms/mcm", "")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerRoleRoutes(mux, service.NewWithDirectory(memory.New(), directory))
	for _, ctx := range []context.Context{context.Background(), delegation.WithAccessToken(context.Background(), targetID, "other-user")} {
		ctx = auth.WithUser(ctx, auth.User{Subject: actorID, Roles: []string{"admin"}})
		r := httptest.NewRequest("GET", "/api/users?username=alex", nil).WithContext(ctx)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status %d", w.Code)
		}
	}
}
