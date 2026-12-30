package transit

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func TestTransit(t *testing.T) {
	token := t.TempDir() + "/token"
	rotate := func(value string) {
		t.Helper()
		if err := os.WriteFile(token, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rotate("first")
	var stored string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/v1/transit/encrypt/mcm":
			if r.Header.Get("X-Vault-Token") != "first" || body["plaintext"] == "" {
				t.Error("bad encrypt")
			}
			stored = body["plaintext"]
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"ciphertext": "vault:v1:opaque", "key_version": "1"}})
		case "/v1/transit/decrypt/mcm":
			if r.Header.Get("X-Vault-Token") != "second" {
				t.Error("stale token")
			}
			if body["ciphertext"] != "vault:v1:opaque" {
				http.Error(w, "sensitive provider message", 403)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"plaintext": stored}})
		default:
			t.Error("wrong endpoint")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	if _, err := New("http://insecure", "mcm", token); err == nil {
		t.Fatal("accepted HTTP")
	}
	c, err := New(srv.URL, "mcm", token)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	const value = `{"password":"example"}`
	text, err := c.Encrypt(t.Context(), "grant/1", json.RawMessage(value))
	if err != nil || text != "vault:v1:opaque" {
		t.Fatal("encrypt failed")
	}
	rotate("second")
	got, err := c.Decrypt(t.Context(), "grant/1", text)
	if err != nil || string(got) != value {
		t.Fatal("decrypt failed")
	}
	if _, err = c.Decrypt(t.Context(), "grant/2", text); err != ErrUnavailable {
		t.Fatal("accepted another grant")
	}
	if _, err = c.Decrypt(t.Context(), "grant/1", "bad"); err != ErrUnavailable {
		t.Fatal("error not sanitized")
	}
}

func TestWorkloadJWT(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/jwt"
	if err := os.WriteFile(file, []byte("projected"), 0600); err != nil {
		t.Fatal(err)
	}
	var logins atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/jwt/login":
			var input map[string]string
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["role"] != "mcm" || input["jwt"] != "projected" || r.Header.Get("X-Vault-Token") != "" {
				t.Error("wrong login")
			}
			logins.Add(1)
			io.WriteString(w, `{"auth":{"client_token":"temporary","lease_duration":300}}`)
		case "/v1/transit/encrypt/mcm":
			if r.Header.Get("X-Vault-Token") != "temporary" {
				t.Error("wrong token")
			}
			io.WriteString(w, `{"data":{"ciphertext":"opaque"}}`)
		default:
			t.Error("wrong endpoint")
		}
	}))
	defer srv.Close()
	ca := dir + "/ca"
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := NewWithIdentity(srv.URL, "mcm", file, "mcm", ca)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = client.Encrypt(t.Context(), "grant", json.RawMessage("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if logins.Load() != 1 {
		t.Fatal("did not reuse short-lived token")
	}
}
