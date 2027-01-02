package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestDeviceLogin(t *testing.T) {
	t.Setenv("MCM_HOME", "")
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	t.Setenv("MCM_TOKEN", "")
	t.Setenv("MCM_DEV_USER", "")
	var challenge atomic.Value
	var polls, probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/me" {
			if r.Header.Get("Authorization") != "Bearer issued" {
				t.Error("wrong dashboard token")
			}
			probes.Add(1)
			fmt.Fprint(w, `{"username":"student","courses":[]}`)
			return
		}
		if r.Method != "POST" || r.FormValue("client_id") != "mcm" {
			t.Error("wrong OAuth request")
		}
		switch r.URL.Path {
		case "/protocol/openid-connect/auth/device":
			if r.FormValue("code_challenge_method") != "S256" || r.FormValue("code_challenge") == "" {
				t.Error("missing PKCE")
			}
			challenge.Store(r.FormValue("code_challenge"))
			fmt.Fprint(w, `{"verification_uri":"https://login.example.org/device","user_code":"ABC-123","device_code":"private-code","interval":1,"expires_in":30}`)
		case "/protocol/openid-connect/token":
			if r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" || r.FormValue("device_code") != "private-code" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != challenge.Load() {
				t.Error("invalid device exchange")
			}
			switch polls.Add(1) {
			case 1:
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
			case 2:
				fmt.Fprint(w, `{"access_token":"issued","refresh_token":"secret","expires_in":3600}`)
			default:
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"access_denied","error_description":"private-code"}`)
			}
		default:
			t.Error("unexpected request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_ISSUER", server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var out, diag bytes.Buffer
	args := []string{"login", "--device"}
	if err := run(ctx, args, &out, &diag); err != nil {
		t.Fatal(err)
	}
	if probes.Load() != 1 || out.String() != "OK\n" || !strings.Contains(diag.String(), "ABC-123") || !strings.Contains(diag.String(), "https://login.example.org/device") || strings.Contains(diag.String(), "private-code") {
		t.Fatal("unexpected device output or missing MCM verification")
	}
	out.Reset()
	err := run(ctx, args, &out, &diag)
	if err == nil || err.Error() != "device login denied" || out.Len() != 0 {
		t.Fatal("expected a safe denial message and empty stdout")
	}
	// A denied login must leave the previous session intact.
	if err = run(ctx, []string{"token"}, &out, io.Discard); err != nil || out.String() != "issued\n" {
		t.Fatal("wrong raw token output")
	}
	out.Reset()
	if err = run(ctx, []string{"--json", "token"}, &out, io.Discard); err != nil || out.String() != "{\"access_token\":\"issued\"}\n" {
		t.Fatal("wrong JSON token output")
	}
	out.Reset()
	t.Setenv("MCM_TOKEN", "external")
	if err = run(ctx, []string{"token"}, &out, io.Discard); err == nil || out.Len() != 0 {
		t.Fatal("should reject environment override")
	}
}
