package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestSession(t *testing.T) {
	t.Setenv("MCM_HOME", "")
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	challenges := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.FormValue("client_id") != "mcm" {
			t.Error("wrong client or method")
		}
		switch r.URL.Path {
		case "/protocol/openid-connect/token":
			w.Header().Set("Content-Type", "application/json")
			switch r.FormValue("grant_type") {
			case "authorization_code":
				if r.FormValue("code") != "valid" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != <-challenges {
					t.Error("incorrect PKCE exchange")
				}
				fmt.Fprint(w, `{"access_token":"initial","refresh_token":"refresh","expires_in":3600}`)
			case "refresh_token":
				if r.FormValue("refresh_token") != "refresh" {
					t.Error("wrong refresh token")
				}
				fmt.Fprint(w, `{"access_token":"renewed","refresh_token":"rotated","expires_in":3600}`)
			default:
				t.Error("unexpected grant")
			}
		case "/protocol/openid-connect/logout":
			if r.FormValue("refresh_token") != "rotated" {
				t.Error("logout did not use latest refresh token")
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s := session{Issuer: server.URL, Server: server.URL, ClientID: "mcm"}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := s.config()
	cfg.RedirectURL = "http://" + listener.Addr().String() + "/callback"
	reader, writer := io.Pipe()
	defer reader.Close()
	c := cli{ctx: ctx, out: io.Discard, diagnostics: writer}
	done := make(chan error, 1)
	go func() {
		token, err := c.authorize(cfg, listener)
		if err == nil {
			s.Token = token
		}
		done <- err
	}()
	scan := bufio.NewScanner(reader)
	if !scan.Scan() || !scan.Scan() {
		t.Fatal("missing authorization URL")
	}
	link, err := url.Parse(scan.Text())
	if err != nil {
		t.Fatal(err)
	}
	q := link.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("redirect_uri") != cfg.RedirectURL {
		t.Fatal("missing authorization parameters")
	}
	challenges <- q.Get("code_challenge")
	for _, state := range []string{"wrong", q.Get("state")} {
		res, err := transport.Get(cfg.RedirectURL + "?code=valid&state=" + state)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if (state == "wrong" && res.StatusCode != 400) || (state != "wrong" && res.StatusCode != 200) {
			t.Fatalf("callback status %d", res.StatusCode)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.Token.AccessToken != "initial" {
		t.Fatal("token missing")
	}
	s.Token.Expiry = time.Now().Add(-time.Hour)
	unlock, err := c.lockSession()
	if err != nil {
		t.Fatal(err)
	}
	err = c.save(s)
	unlock()
	if err != nil {
		t.Fatal(err)
	}
	path, err := sessionFile()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("session is readable by others")
	}
	c.base = "https://other.invalid"
	if err = c.resume(); err == nil {
		t.Fatal("used credentials for another server")
	}
	c.base = ""
	t.Setenv("MCM_TOKEN", "")
	t.Setenv("MCM_DEV_USER", "")
	t.Setenv("MCM_URL", server.URL)
	var out bytes.Buffer
	if err = run(ctx, []string{"token"}, &out, io.Discard); err != nil || out.String() != "renewed\n" {
		t.Fatalf("token refresh: %v", err)
	}
	if err = c.logout(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("session survived logout")
	}
}

func TestRejectUntrustedURLs(t *testing.T) {
	for _, s := range []string{"http://example.org", "https://user:pass@example.org", "https://host/?query", "https://host/#fragment", "localhost:8080"} {
		if checkURL(s) == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
