package driver

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

const KubernetesType = "kubernetes"

type KubernetesFactory struct{}

type clusterConfig struct {
	CertificateOptions
	Server               string `json:"server" jsonschema:"description=HTTPS origin of the Kubernetes API server,pattern=^https://"`
	CertificateAuthority string `json:"certificateAuthority,omitempty" jsonschema:"description=PEM CA bundle. Omit for system trust roots.,minLength=1"`
	Token                string `json:"token" jsonschema:"description=Bearer token for the target cluster,minLength=1"`
}

func (KubernetesFactory) Type() string            { return KubernetesType }
func (KubernetesFactory) Schema() json.RawMessage { return schemaFor[clusterConfig]() }

var bearerToken = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)

func parseCluster(raw json.RawMessage) (clusterConfig, *x509.CertPool, error) {
	var cfg clusterConfig
	if json.Unmarshal(raw, &cfg) != nil || !bearerToken.MatchString(cfg.Token) {
		return clusterConfig{}, nil, resource.ErrProvisionerInput
	}
	u, err := url.Parse(cfg.Server)
	if err != nil ||
		u.Scheme != "https" ||
		u.Hostname() == "" ||
		u.User != nil ||
		u.RawQuery != "" ||
		u.ForceQuery ||
		u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return clusterConfig{}, nil, resource.ErrProvisionerInput
	}
	cfg.Server = "https://" + u.Host
	var roots *x509.CertPool
	if cfg.CertificateAuthority != "" {
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(cfg.CertificateAuthority)) {
			return clusterConfig{}, nil, resource.ErrProvisionerInput
		}
	}
	return cfg, roots, nil
}

// Moving an existing target would strand grants on the original cluster.
func (KubernetesFactory) ValidateConfig(previous, next json.RawMessage) error {
	cfg, _, err := parseCluster(next)
	if err != nil {
		return err
	}
	if err := cfg.CertificateOptions.validate(); err != nil {
		return err
	}
	if previous != nil {
		old, _, err := parseCluster(previous)
		if err != nil || old.Server != cfg.Server {
			return resource.ErrProvisionerInput
		}
	}
	return nil
}

func (KubernetesFactory) New(p resource.ProvisionerRecord) (Provisioner, error) {
	cfg, roots, err := parseCluster(p.Spec)
	if err != nil {
		return nil, err
	}
	c := newCluster(p, cfg.Server, roots)
	c.token = cfg.Token
	c.options = cfg.CertificateOptions
	c.caPEM = []byte(cfg.CertificateAuthority)
	return c, nil
}

func newCluster(p resource.ProvisionerRecord, server string, roots *x509.CertPool) *cluster {
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    roots,
				MinVersion: tls.VersionTLS12,
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &cluster{id: p.ID, name: p.Name, kind: p.Type, server: server, client: client}
}

type cluster struct {
	options                              CertificateOptions
	caPEM                                []byte
	id                                   int64
	name, kind, server, token, tokenFile string
	client                               *http.Client
}

func (c *cluster) ID() int64    { return c.id }
func (c *cluster) Name() string { return c.name }
func (c *cluster) Type() string { return c.kind }
func (c *cluster) Close() error {
	c.client.CloseIdleConnections()
	return nil
}

func (c *cluster) Health(ctx context.Context) error {
	var info struct {
		GitVersion string `json:"gitVersion"`
	}
	code, err := c.request(ctx, http.MethodGet, "/version", nil, &info)
	if err != nil || code != 200 || strings.TrimSpace(info.GitVersion) == "" {
		return resource.ErrUnhealthy
	}
	return nil
}

// Never forward server errors, request headers, or response bodies to clients.
func (c *cluster) request(ctx context.Context, method, path string, body, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, resource.ErrConfiguration
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.server+path, reader)
	if err != nil {
		return 0, resource.ErrConfiguration
	}
	token := c.token
	if c.tokenFile != "" {
		// Kubernetes replaces projected tokens while the provisioner stays cached.
		token, err = readClusterToken(c.tokenFile)
		if err != nil {
			return 0, err
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, resource.ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && out != nil {
		if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
			return 0, resource.ErrUnavailable
		}
	}
	return resp.StatusCode, nil
}
