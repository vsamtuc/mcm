package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDevelAuthControllerLoginSetsCookie(t *testing.T) {
	t.Parallel()
	ctrl := newDevelAuthController(AuthConfig{SessionCookie: "dev-cookie"})
	mux := http.NewServeMux()
	ctrl.register(mux)

	req := httptest.NewRequest(http.MethodGet, LoginPath+"?sub=prof-1&roles=professor", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusFound)
	}
	var raw string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "dev-cookie" {
			raw = c.Value
		}
	}
	if raw == "" {
		t.Fatalf("expected dev cookie to be set")
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatalf("parse cookie: %v", err)
	}
	if vals.Get("sub") != "prof-1" || vals.Get("roles") != "professor" {
		t.Fatalf("unexpected cookie payload: %v", vals)
	}
}

func TestDevelAuthControllerPersonaPreset(t *testing.T) {
	t.Parallel()
	ctrl := newDevelAuthController(AuthConfig{SessionCookie: "dev-cookie"})
	mux := http.NewServeMux()
	ctrl.register(mux)

	req := httptest.NewRequest(http.MethodGet, LoginPath+"?persona=student", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusFound)
	}
	var raw string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "dev-cookie" {
			raw = c.Value
		}
	}
	if raw == "" {
		t.Fatalf("expected dev cookie to be set")
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatalf("parse cookie: %v", err)
	}
	if vals.Get("sub") != "dev-student" {
		t.Fatalf("expected student subject, got %q", vals.Get("sub"))
	}
	if roles := vals.Get("roles"); roles != "student" {
		t.Fatalf("expected student role, got %q", roles)
	}
}

func TestLogoutNeverForwardsAccessToken(t *testing.T) {
	ctrl := &authController{sessionCookie: SessionCookieName, browserIssuer: "https://identity.example/realms/mcm", clientID: "mcm"}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "https://mcm.example/auth/callback", nil)
	expires := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	ctrl.setSessionCookies(rec, req, "access-only", expires, "id-only", expires)
	logout := httptest.NewRequest("POST", "https://mcm.example/auth/logout", nil)
	cookies := rec.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatal("missing session cookies")
	}
	for _, c := range cookies {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !c.Expires.Equal(expires) {
			t.Fatalf("bad cookie flags for %s", c.Name)
		}
		if c.Name == SessionCookieName && (c.Value != "access-only" || c.Path != "/") {
			t.Fatal("bad session cookie")
		}
		if c.Name == logoutCookieName && (c.Value != "id-only" || c.Path != LogoutPath) {
			t.Fatal("bad logout cookie")
		}
		logout.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	ctrl.logout(rec, logout)
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || location.Query().Get("id_token_hint") != "id-only" || strings.Contains(location.String(), "access-only") {
		t.Fatal("invalid logout hint")
	}
	cleared := map[string]string{}
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = c.Path
		}
	}
	if cleared[logoutCookieName] != LogoutPath || cleared[SessionCookieName] != "/" {
		t.Fatal("session cookies not cleared")
	}
}
