// Package transit keeps encryption keys in OpenBao. Only ciphertext is persisted by MCM.
package transit

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

var ErrUnavailable = errors.New("secret service unavailable")

type Client struct {
	endpoint, key, tokenFile string
	role                     string
	mu                       sync.Mutex
	cached                   string
	expires                  time.Time
	http                     *http.Client
}

func New(address, key, tokenFile string) (*Client, error) {
	return NewWithIdentity(address, key, tokenFile, "", "")
}

// An empty role selects a direct OpenBao token. With a role, the token file
// contains a rotating workload JWT exchanged for a short-lived client token.
func NewWithIdentity(address, key, tokenFile, role, caFile string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(key) || tokenFile == "" {
		return nil, errors.New("configure MCM_BAO_ADDR (HTTPS origin), MCM_BAO_KEY and MCM_BAO_TOKEN_FILE together")
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if caFile != "" {
		ca, err := os.ReadFile(caFile)
		roots := x509.NewCertPool()
		if err != nil || !roots.AppendCertsFromPEM(ca) {
			return nil, errors.New("invalid OpenBao CA file")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		client.Transport = transport
	}
	return &Client{endpoint: "https://" + u.Host + "/v1/", key: key, tokenFile: tokenFile, role: role, http: client}, nil
}

// Include the intended use inside the encrypted message to reject ciphertext
// copied between grants or from a provisioner into a student grant.
type message struct {
	Purpose string          `json:"purpose"`
	Value   json.RawMessage `json:"value"`
}

func (c *Client) Encrypt(ctx context.Context, purpose string, value json.RawMessage) (string, error) {
	plain, err := json.Marshal(message{purpose, value})
	if err != nil {
		return "", ErrUnavailable
	}
	return c.call(ctx, "encrypt", "plaintext", base64.StdEncoding.EncodeToString(plain), "ciphertext")
}
func (c *Client) Decrypt(ctx context.Context, purpose, ciphertext string) (json.RawMessage, error) {
	encoded, err := c.call(ctx, "decrypt", "ciphertext", ciphertext, "plaintext")
	if err != nil {
		return nil, err
	}
	plain, err := base64.StdEncoding.DecodeString(encoded)
	var m message
	if err != nil || json.Unmarshal(plain, &m) != nil || m.Purpose != purpose || len(m.Value) == 0 || m.Value[0] != '{' {
		return nil, ErrUnavailable
	}
	return m.Value, nil
}

func (c *Client) call(ctx context.Context, operation, field, value, result string) (string, error) {
	token, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]string{field: value})
	if err != nil {
		return "", ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"transit/"+operation+"/"+c.key, bytes.NewReader(body))
	if err != nil {
		return "", ErrUnavailable
	}
	req.Header.Set("X-Vault-Token", token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden && c.role != "" {
		c.mu.Lock()
		if token == c.cached {
			c.cached = ""
		}
		c.mu.Unlock()
	}
	var out struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	var text string
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out) != nil || json.Unmarshal(out.Data[result], &text) != nil || text == "" {
		return "", ErrUnavailable
	}
	return text, nil
}

func (c *Client) token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != "" && time.Now().Before(c.expires) {
		return c.cached, nil
	}
	raw, err := os.ReadFile(c.tokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" {
		return "", ErrUnavailable
	}
	if c.role == "" {
		return token, nil
	}
	body, err := json.Marshal(map[string]string{"role": c.role, "jwt": token})
	if err != nil {
		return "", ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"auth/jwt/login", bytes.NewReader(body))
	if err != nil {
		return "", ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", ErrUnavailable
	}
	defer resp.Body.Close()
	var out struct {
		Auth struct {
			Token string `json:"client_token"`
			TTL   int    `json:"lease_duration"`
		} `json:"auth"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&out) != nil || out.Auth.Token == "" || out.Auth.TTL <= 0 {
		return "", ErrUnavailable
	}
	c.cached = out.Auth.Token
	c.expires = time.Now().Add(time.Duration(out.Auth.TTL) * time.Second * 4 / 5)
	return c.cached, nil
}
