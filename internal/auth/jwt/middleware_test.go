package jwt

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTokenFromRequest(t *testing.T) {
	t.Parallel()
	mw := &Middleware{cookieName: "mcm_access"}

	t.Run("authorization header", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "http://example.org", nil)
		req.Header.Set("Authorization", "Bearer abc.def")
		token, err := mw.tokenFromRequest(req)
		if err != nil {
			t.Fatalf("tokenFromRequest() error = %v", err)
		}
		if token != "abc.def" {
			t.Fatalf("tokenFromRequest() = %q, want %q", token, "abc.def")
		}
	})

	t.Run("session cookie", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "http://example.org", nil)
		req.AddCookie(&http.Cookie{Name: "mcm_access", Value: "cookie-token"})
		token, err := mw.tokenFromRequest(req)
		if err != nil {
			t.Fatalf("tokenFromRequest() error = %v", err)
		}
		if token != "cookie-token" {
			t.Fatalf("tokenFromRequest() = %q, want %q", token, "cookie-token")
		}
	})

	t.Run("missing token", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "http://example.org", nil)
		if _, err := mw.tokenFromRequest(req); err == nil {
			t.Fatalf("expected error for missing token")
		}
	})
}

func TestOnlyRealmAndMCMRoles(t *testing.T) {
	claims := keycloakClaims{RealmAccess: clientAccess{Roles: []string{"student"}}, ResourceAccess: map[string]clientAccess{
		"other": {Roles: []string{"admin"}}, "mcm": {Roles: []string{"student", "professor"}},
	}}
	got := claims.rolesFor("mcm")
	if len(got) != 2 || !slices.Contains(got, "student") || !slices.Contains(got, "professor") {
		t.Fatalf("roles %v", got)
	}
}

func TestAccessClaims(t *testing.T) {
	for _, tc := range []struct {
		kind, client string
		want         bool
	}{
		{"Bearer", "mcm", true}, {"ID", "mcm", false}, {"Bearer", "other", false}, {"", "mcm", false},
	} {
		c := keycloakClaims{Type: tc.kind, AuthorizedParty: tc.client}
		if c.validFor("mcm") != tc.want {
			t.Errorf("%s %s", tc.kind, tc.client)
		}
	}
}
