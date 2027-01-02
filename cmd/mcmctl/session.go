package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const callbackHost = "127.0.0.1:8765"
const callbackURL = "http://" + callbackHost + "/callback"

type session struct {
	Server   string
	Issuer   string
	ClientID string
	Token    *oauth2.Token
	Offline  bool
}

func (s session) config() oauth2.Config {
	base := s.Issuer + "/protocol/openid-connect/"
	scopes := []string{"openid", "profile", "email"}
	if s.Offline {
		scopes = append(scopes, "offline_access")
	}
	return oauth2.Config{ClientID: s.ClientID, RedirectURL: callbackURL, Scopes: scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL: base + "auth", TokenURL: base + "token",
			DeviceAuthURL: base + "auth/device",
			AuthStyle:     oauth2.AuthStyleInParams,
		}}
}

func sessionFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mcmctl", "session.json"), nil
}

func (c *cli) sessionPath() (string, error) {
	if c.credential != "" {
		return c.credential, nil
	}
	if c.home != "" {
		return filepath.Join(c.home, "session.json"), nil
	}
	return sessionFile()
}

func (c *cli) lockSession() (func(), error) {
	path, err := c.sessionPath()
	if err != nil {
		return nil, err
	}
	return lockFile(c.ctx, path)
}

func (c *cli) save(s session) error {
	path, err := c.sessionPath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return atomicWrite(path, data)
}

func (c *cli) load() (session, error) {
	var s session
	path, err := c.sessionPath()
	if err != nil {
		return s, err
	}
	data, err := readPrivateFile(path)
	if err != nil {
		return s, err
	}
	if json.Unmarshal(data, &s) != nil || s.Token == nil || s.ClientID == "" || checkURL(s.Server) != nil || checkURL(s.Issuer) != nil {
		return s, errors.New("invalid session, sign in again")
	}
	if c.base != "" && c.base != s.Server {
		return s, errors.New("saved session belongs to another MCM server, sign in again")
	}
	if c.server != nil && (c.server.Issuer != s.Issuer || c.server.ClientID != s.ClientID) {
		return s, errors.New("credential belongs to another issuer or client, restore the context or choose a new user name")
	}
	c.base = s.Server
	return s, nil
}

func (c *cli) checkBinding() error {
	_, err := c.load()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (c *cli) resume() error {
	// Read only after locking so concurrent commands pick up rotated tokens.
	unlock, err := c.lockSession()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := c.load()
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("run mcmctl login or set MCM_URL and MCM_TOKEN")
	}
	if err != nil {
		return err
	}
	if !s.Token.Valid() {
		cfg := s.config()
		ctx := context.WithValue(c.ctx, oauth2.HTTPClient, c.httpClient())
		s.Token, err = cfg.TokenSource(ctx, s.Token).Token()
		if err != nil {
			if s.Offline {
				return errors.New("could not refresh offline access, check Keycloak or run mcmctl login --offline again")
			}
			return errors.New("could not refresh the session, run mcmctl login")
		}
		if err = c.save(s); err != nil {
			return err
		}
	}
	c.token = s.Token.AccessToken
	return nil
}

func (c *cli) login(args []string) error {
	if c.token != "" || c.dev != "" {
		return errors.New("unset MCM_TOKEN and MCM_DEV_USER before login")
	}
	var s session
	f := flag.NewFlagSet("login", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	c.contextFlag(f)
	f.BoolVar(&s.Offline, "offline", false, "request offline access")
	device := f.Bool("device", false, "authorize on another device")
	f.StringVar(&s.Issuer, "issuer", os.Getenv("MCM_ISSUER"), "Keycloak realm URL")
	f.StringVar(&s.ClientID, "client-id", "", "Keycloak public client")
	if err := f.Parse(args); err != nil {
		return err
	}
	s.Issuer = strings.TrimRight(s.Issuer, "/")
	if err := c.selectContext(); err != nil {
		return err
	}
	if c.base == "" {
		return errors.New("set MCM_URL or --url")
	}
	s.Server = c.base
	if c.server != nil {
		if (s.Issuer != "" && s.Issuer != c.server.Issuer) || (s.ClientID != "" && s.ClientID != c.server.ClientID) {
			return errors.New("issuer or client ID conflicts with the selected context")
		}
		s.Issuer, s.ClientID = c.server.Issuer, c.server.ClientID
		// Check before contacting a changed endpoint, then again at commit time
		// in case another login finished during browser authorization.
		if err := c.checkBinding(); err != nil {
			return err
		}
	} else if s.ClientID == "" {
		s.ClientID = "mcm"
	}
	if f.NArg() != 0 || checkURL(s.Issuer) != nil {
		return errors.New("provide a trusted Keycloak realm URL with --issuer or MCM_ISSUER")
	}
	var token *oauth2.Token
	var err error
	if *device {
		token, err = c.authorizeDevice(s.config())
	} else {
		listener, listenErr := net.Listen("tcp4", callbackHost)
		if listenErr != nil {
			return fmt.Errorf("cannot listen for Keycloak callback: %w", listenErr)
		}
		token, err = c.authorize(s.config(), listener)
	}
	if err != nil {
		if s.Offline && c.ctx.Err() == nil {
			return fmt.Errorf("%w (offline login requires the offline_access realm role and client scope)", err)
		}
		return err
	}
	if s.Offline {
		scope, _ := token.Extra("scope").(string)
		if token.RefreshToken == "" || !slices.Contains(strings.Fields(scope), "offline_access") {
			return errors.New("Keycloak did not grant offline access, check the offline_access role and client scope")
		}
	}
	s.Token = token
	// Only replace the previous session once MCM accepts the new token.
	probe := *c
	probe.token = token.AccessToken
	probe.out = io.Discard
	if err := probe.command([]string{"dashboard"}); err != nil {
		return err
	}
	unlock, err := c.lockSession()
	if err != nil {
		return err
	}
	defer unlock()
	if c.server != nil {
		if err := c.checkBinding(); err != nil {
			return err
		}
	}
	if err := c.save(s); err != nil {
		return err
	}
	return c.success()
}

func (c *cli) authorize(cfg oauth2.Config, l net.Listener) (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Minute)
	defer cancel()
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	codes := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		q := r.URL.Query()
		if r.Host != l.Addr().String() || q.Get("state") != state {
			http.Error(w, "Invalid login request", 400)
			return
		}
		code := q.Get("code")
		if q.Get("error") != "" {
			code = ""
		}
		select {
		case codes <- code:
			fmt.Fprintln(w, "Return to mcmctl to check your sign-in result. You can close this tab.")
		default:
			http.Error(w, "Callback already received", 409)
		}
	})
	server := http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(l) }()
	defer server.Close()
	fmt.Fprintln(c.diagnostics, "Open this link in a browser on this machine to sign in or register:")
	fmt.Fprintln(c.diagnostics, cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)))
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-stopped:
		return nil, err
	case code := <-codes:
		if code == "" {
			return nil, errors.New("Keycloak login was cancelled or denied")
		}
		token, err := cfg.Exchange(context.WithValue(ctx, oauth2.HTTPClient, c.httpClient()), code, oauth2.VerifierOption(verifier))
		if err != nil {
			return nil, errors.New("Keycloak code exchange failed, check the client and callback URL")
		}
		return token, nil
	}
}

func (c *cli) logout() error {
	unlock, err := c.lockSession()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := c.load()
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("run mcmctl login or set MCM_URL and MCM_TOKEN")
	}
	if err != nil {
		return err
	}
	path, err := c.sessionPath()
	if err != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	if s.Token.RefreshToken != "" {
		data := url.Values{"client_id": {s.ClientID}, "refresh_token": {s.Token.RefreshToken}}
		endpoint := "logout"
		if s.Offline {
			endpoint = "revoke"
			data.Del("refresh_token")
			data.Set("token", s.Token.RefreshToken)
			data.Set("token_type_hint", "refresh_token")
		}
		req, err := http.NewRequestWithContext(c.ctx, "POST", s.Issuer+"/protocol/openid-connect/"+endpoint, strings.NewReader(data.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := c.httpClient().Do(req)
		if err == nil {
			res.Body.Close()
		}
		if err != nil || res.StatusCode/100 != 2 {
			return errors.New("local session removed, Keycloak logout or revocation could not be confirmed")
		}
	}
	return c.success()
}

// Device authorization needs only outbound requests. Keep the device code
// private and reserve stdout for the command result.
func (c *cli) authorizeDevice(cfg oauth2.Config) (*oauth2.Token, error) {
	ctx := context.WithValue(c.ctx, oauth2.HTTPClient, c.httpClient())
	verifier := oauth2.GenerateVerifier()
	grant, err := cfg.DeviceAuth(ctx, oauth2.S256ChallengeOption(verifier))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot start device login, check the issuer and enable the OAuth 2.0 Device Authorization Grant on the Keycloak client")
	}
	if grant.DeviceCode == "" || grant.UserCode == "" || grant.Expiry.IsZero() || grant.Interval < 0 || grant.Interval > 86400 || checkURL(grant.VerificationURI) != nil {
		return nil, errors.New("invalid device authorization response from Keycloak")
	}
	fmt.Fprintf(c.diagnostics, "Open %s on a trusted device and enter code %s\nWaiting for authorization...\n", clean(grant.VerificationURI), clean(grant.UserCode))
	token, err := cfg.DeviceAccessToken(ctx, grant, oauth2.VerifierOption(verifier))
	if err == nil {
		return token, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var oauthErr *oauth2.RetrieveError
	if errors.As(err, &oauthErr) {
		switch oauthErr.ErrorCode {
		case "access_denied":
			return nil, errors.New("device login denied")
		case "expired_token":
			return nil, errors.New("device code expired, run mcmctl login --device again")
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, errors.New("device code expired, run mcmctl login --device again")
	}
	return nil, errors.New("device login failed, check the Keycloak connection and try again")
}
