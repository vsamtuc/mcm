package main

import (
	"bytes"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func testContexts(t *testing.T, server string) string {
	t.Helper()
	home := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(k, home)
	}
	for _, k := range []string{"MCM_HOME", "MCM_URL", "MCM_ISSUER", "MCM_COURSE", "MCM_TOKEN", "MCM_DEV_USER"} {
		t.Setenv(k, "")
	}
	path, err := (&cli{}).configPath()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`apiVersion: mcm/v1
kind: Config
current-context: prod
servers:
  - {name: main, server: "%[1]s", issuer: "%[1]s", client-id: mcm}
  - {name: local, server: https://dev.example, issuer: https://id.example, client-id: dev}
users:
  - name: alice
  - name: bob
  - name: alice-dev
contexts:
  - {name: prod, server: main, user: alice}
  - {name: alias, server: main, user: alice}
  - {name: other, server: main, user: bob}
  - {name: dev, server: local, user: alice-dev}
`, server)
	if err = os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func seedCredential(t *testing.T, name, access string, expired bool) string {
	t.Helper()
	c := cli{ctx: t.Context(), contextName: name}
	if err := c.selectContext(); err != nil {
		t.Fatal(err)
	}
	token := &oauth2.Token{AccessToken: access, RefreshToken: "offline-secret", Expiry: time.Now().Add(time.Hour)}
	if expired {
		token.Expiry = time.Now().Add(-time.Hour)
	}
	unlock, err := c.lockSession()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	s := session{Issuer: c.server.Issuer, Server: c.base, ClientID: c.server.ClientID, Offline: true, Token: token}
	if err = c.save(s); err != nil {
		t.Fatal(err)
	}
	return c.credential
}

func invokeCLI(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(t.Context(), args, &out, io.Discard); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return strings.TrimSpace(out.String())
}

func TestContextSelection(t *testing.T) {
	path := testContexts(t, "https://prod.example")
	cred := seedCredential(t, "prod", "alice-secret", false)
	seedCredential(t, "other", "bob-secret", false)
	seedCredential(t, "dev", "dev-secret", false)
	if invokeCLI(t, "--context", "other", "token") != "bob-secret" || invokeCLI(t, "token") != "alice-secret" {
		t.Fatal("one-shot override changed current context")
	}
	invokeCLI(t, "config", "use-context", "dev")
	for _, args := range [][]string{{"config", "get-contexts"}, {"--json", "config", "get-contexts"}} {
		listing := invokeCLI(t, args...)
		if strings.Contains(listing, "secret") || !strings.Contains(listing, "alice-dev") || !strings.Contains(listing, "prod") {
			t.Fatal("invalid context listing")
		}
	}
	for _, args := range [][]string{{"config", "use-context", "missing"}, {"--context", "missing", "token"}, {"--url", "https://prod.example", "token"}, {"login", "--context", "prod", "--issuer", "https://dev.example"}} {
		if run(t.Context(), args, io.Discard, io.Discard) == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if invokeCLI(t, "token") != "dev-secret" {
		t.Fatal("wrong current context")
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{path, cred, filepath.Dir(cred)} {
			if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatal("insecure file or directory")
			}
		}
		if err := os.Chmod(cred, 0644); err != nil {
			t.Fatal(err)
		}
		if run(t.Context(), []string{"--context", "prod", "token"}, io.Discard, io.Discard) == nil {
			t.Fatal("accepted readable credential")
		}
	}
	t.Setenv("MCM_TOKEN", "external")
	if run(t.Context(), []string{"--context", "dev", "dashboard"}, io.Discard, io.Discard) == nil {
		t.Fatal("mixed credentials")
	}
}

func TestContextBinding(t *testing.T) {
	path := testContexts(t, "https://prod.example")
	seedCredential(t, "prod", "private", false)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for field, replacement := range map[string]string{
		"server: \"https://prod.example\"": "server: https://other.example",
		"issuer: \"https://prod.example\"": "issuer: https://other.example",
		"client-id: mcm":                   "client-id: other",
		"name: alice\n":                    "name: ../x\n",
		"user: alice}":                     "user: alice-dev}",
		"current-context: prod":            "current-context: missing",
	} {
		modified := strings.Replace(string(data), field, replacement, 1)
		if err = os.WriteFile(path, []byte(modified), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if run(t.Context(), []string{"token"}, &out, io.Discard) == nil || out.Len() != 0 {
			t.Errorf("accepted changed %s", field)
		}
	}
}

func TestOfflineDeviceRotationAndRevocation(t *testing.T) {
	var refreshes, revocations atomic.Int32
	var denyOffline atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/protocol/openid-connect/auth/device":
			if !strings.Contains(r.FormValue("scope"), "offline_access") {
				t.Error("missing offline scope")
			}
			fmt.Fprint(w, `{"verification_uri":"https://login.example/device","user_code":"ABC","device_code":"private","interval":1,"expires_in":30}`)
		case "/protocol/openid-connect/token":
			if r.FormValue("grant_type") == "refresh_token" {
				refreshes.Add(1)
				if r.FormValue("refresh_token") != "first" {
					t.Error("wrong refresh token")
				}
				fmt.Fprint(w, `{"access_token":"fresh","refresh_token":"rotated","expires_in":3600}`)
			} else if denyOffline.Load() {
				fmt.Fprint(w, `{"scope":"openid","access_token":"regular","refresh_token":"online","expires_in":3600}`)
			} else {
				fmt.Fprint(w, `{"scope":"openid offline_access","access_token":"initial","refresh_token":"first","expires_in":1}`)
			}
		case "/api/me":
			if r.Header.Get("Authorization") != "Bearer initial" {
				t.Error("wrong probe")
			}
			fmt.Fprint(w, `{"username":"student","courses":[]}`)
		case "/protocol/openid-connect/revoke":
			if r.FormValue("token") != "rotated" || r.FormValue("token_type_hint") != "refresh_token" || r.FormValue("client_id") != "mcm" {
				t.Error("incorrect revocation")
			}
			revocations.Add(1)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	path := testContexts(t, server.URL)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "ca.crt"), cert, 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, bytes.Replace(data, []byte("client-id: mcm"), []byte("client-id: mcm, certificate-authority: ca.crt"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	seedCredential(t, "other", "unrelated", false)
	invokeCLI(t, "login", "--context", "prod", "--device", "--offline")
	// The initial token has less than oauth2's expiry margin remaining.
	done := make(chan error, 5)
	for range cap(done) {
		go func() {
			var out bytes.Buffer
			err := run(t.Context(), []string{"token"}, &out, io.Discard)
			if err == nil && out.String() != "fresh\n" {
				err = fmt.Errorf("wrong token")
			}
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	denyOffline.Store(true)
	err = run(t.Context(), []string{"--context", "prod", "login", "--offline", "--device"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "offline_access") || invokeCLI(t, "token") != "fresh" {
		t.Fatal("missing offline scope should fail without replacing saved credentials")
	}
	invokeCLI(t, "logout", "--context", "alias")
	if refreshes.Load() != 1 || revocations.Load() != 1 {
		t.Fatal("expected one refresh and one revocation")
	}
	if run(t.Context(), []string{"token"}, io.Discard, io.Discard) == nil {
		t.Fatal("shared credential survived logout")
	}
	if invokeCLI(t, "--context", "other", "token") != "unrelated" {
		t.Fatal("logout affected unrelated credential")
	}
}

func TestOfflineErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant","error_description":"private"}`)
	}))
	defer server.Close()
	testContexts(t, server.URL)
	path := seedCredential(t, "prod", "expired", true)

	err := run(t.Context(), []string{"token"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "login --offline") || strings.Contains(err.Error(), "private") {
		t.Fatal("unsafe or missing refresh error")
	}
	err = run(t.Context(), []string{"logout"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "revocation") {
		t.Fatal("unconfirmed revocation")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("local credential survived failed revocation")
	}
}

func TestHomeIsolation(t *testing.T) {
	path := testContexts(t, "https://prod.example")
	seedCredential(t, "prod", "personal", false)
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCM_HOME", home)
	expectCLIError(t, "token", "run mcmctl login")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, "config.yaml"), data, 0600); err != nil {
		t.Fatal(err)
	}
	invokeCLI(t, "config", "use-context", "other")
	expectCLIError(t, "token", "run mcmctl login")
	if got := invokeCLI(t, "--home", filepath.Dir(path), "token"); got != "personal" {
		t.Fatal("flag did not override environment")
	}
	if !strings.Contains(invokeCLI(t, "--json", "config", "get-contexts"), `"current_context":"other"`) {
		t.Fatal("changed the wrong config")
	}
	expectCLIError(t, "--home= token", "expected a directory")
	t.Setenv("MCM_HOME", "")
	if got := invokeCLI(t, "token"); got != "personal" {
		t.Fatal("personal credential changed")
	}
}

func TestHomeDoesNotFallBackToLegacySession(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	for _, key := range []string{"MCM_URL", "MCM_TOKEN", "MCM_DEV_USER", "MCM_HOME"} {
		t.Setenv(key, "")
	}
	save := func(home, token string) {
		c := cli{ctx: t.Context(), home: home}
		unlock, err := c.lockSession()
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if err = c.save(session{Server: "https://api.example", Issuer: "https://id.example", ClientID: "mcm", Token: &oauth2.Token{AccessToken: token}}); err != nil {
			t.Fatal(err)
		}
	}
	save("", "legacy")
	other := filepath.Join(dir, "isolated")
	t.Setenv("MCM_HOME", other)
	expectCLIError(t, "token", "run mcmctl login")
	expectCLIError(t, "logout", "run mcmctl login")
	save(other, "isolated")
	if invokeCLI(t, "token") != "isolated" {
		t.Fatal("wrong isolated token")
	}
	invokeCLI(t, "logout")
	t.Setenv("MCM_HOME", "")
	if invokeCLI(t, "token") != "legacy" {
		t.Fatal("legacy session changed")
	}
}
