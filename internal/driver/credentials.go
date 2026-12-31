package driver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/resource"
)

const CredentialsClass = "kubernetes-credentials"

// CertificateOptions is controlled by provisioner administrators only.
// ClientServer is for downloaded kubeconfigs. MCM never sends its token there.
type CertificateOptions struct {
	Approve      bool   `json:"approveClientCSRs,omitempty" jsonschema:"description=Approve verified MCM client certificate requests"`
	ClientServer string `json:"clientServer,omitempty" jsonschema:"pattern=^https://,description=Student-facing API origin"`
}

func (o CertificateOptions) validate() error {
	if o.ClientServer == "" {
		return nil
	}
	u, err := url.Parse(o.ClientServer)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return resource.ErrProvisionerInput
	}
	return nil
}

func CertificateSigningEnabled(p resource.ProvisionerRecord) bool {
	var opts CertificateOptions
	return json.Unmarshal(p.Spec, &opts) == nil && opts.Approve && opts.validate() == nil
}

type KubernetesCredentials struct{}

type certificateSet struct {
	Limit int `json:"limit,omitempty" jsonschema:"minimum=1,maximum=1,default=1"`
}

type certificateSpec struct {
	Username string    `json:"username" jsonschema:"pattern=^mcm:.+"`
	Claim    string    `json:"claim" jsonschema:"format=uuid"`
	Deadline time.Time `json:"expires_at"`
}

type certificateStatus struct {
	Phase      string     `json:"phase" jsonschema:"enum=Prepared,enum=Signing,enum=Issued,enum=Released"`
	PublicName string     `json:"public_name,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
}

// Only the encrypted, incomplete grant contains Request. Completed grants
// expose a self-contained kubeconfig and the PEM pair through the secret API.
type certificateSecrets struct {
	Key         string          `json:"private_key"`
	Request     string          `json:"request,omitempty"`
	Certificate string          `json:"certificate,omitempty"`
	Kubeconfig  json.RawMessage `json:"kubeconfig,omitempty"`
}

func (KubernetesCredentials) Class() resource.ResourceClass {
	return resource.ResourceClass{
		Name: CredentialsClass, Version: "v1",
		Description: "Personal Kubernetes client certificate and key. Expiry is required. " +
			"Release removes access in MCM. Downloaded certificates remain valid until expiry.",
		OwnerTypes:       []resource.ResourceOwnerType{resource.OwnerTypeStudent},
		ProvisionerTypes: []string{KubernetesType, LocalKubernetesType},
	}
}

func (KubernetesCredentials) Schemas() Schemas {
	return Schemas{
		SetSpec:         schemaFor[certificateSet](),
		ResourceSpec:    schemaFor[certificateSpec](),
		ResourceStatus:  schemaFor[certificateStatus](),
		ResourceSecrets: schemaFor[certificateSecrets](),
	}
}

func (KubernetesCredentials) ValidateSet(_ context.Context, set resource.ResourceSet) error {
	limit, err := set.OwnerLimit()
	if err != nil || limit != 1 || set.OwnerType != resource.OwnerTypeStudent || set.ExpiresAt == nil {
		return fmt.Errorf("%w: certificates require student ownership, limit one and an expiry", resource.ErrConfiguration)
	}
	return nil
}

func (d KubernetesCredentials) BuildSpec(ctx context.Context, in SpecInput) (json.RawMessage, error) {
	if err := d.ValidateSet(ctx, in.Set); err != nil {
		return nil, err
	}
	if in.Student == nil || in.Team != nil || in.Student.Username == "" ||
		strings.ContainsFunc(in.Student.Username, unicode.IsControl) || uuid.Validate(in.ClaimID) != nil {
		return nil, resource.ErrConfiguration
	}
	return json.Marshal(certificateSpec{
		Username: "mcm:" + in.Student.Username, Claim: in.ClaimID, Deadline: in.Set.ExpiresAt.UTC(),
	})
}

func certificateResult(status certificateStatus, secret *certificateSecrets) (Result, error) {
	raw, err := json.Marshal(status)
	if err != nil {
		return Result{}, err
	}
	r := Result{Status: raw, Completed: status.Phase == "Issued" || status.Phase == "Released"}
	if !r.Completed {
		r.RequeueAfter = time.Second
	}
	if secret != nil {
		r.Secrets, err = json.Marshal(secret)
	}
	return r, err
}

// Persist the key and exact CSR before the first external operation. A crash
// after submitting or approving must never generate a second key on retry.
func prepareCertificate(spec certificateSpec) (Result, error) {
	if time.Until(spec.Deadline) < minimumWindow {
		return Result{}, resource.ErrExpired
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Result{}, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Result{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: spec.Username},
	}, key)
	if err != nil {
		return Result{}, err
	}
	return certificateResult(certificateStatus{Phase: "Prepared"}, &certificateSecrets{
		Key:     string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		Request: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr})),
	})
}

func (KubernetesCredentials) Apply(ctx context.Context, in OperationInput) (Result, error) {
	c, ok := in.Provisioner.(*cluster)
	var spec certificateSpec
	if !ok || !c.options.Approve || json.Unmarshal(in.Resource.Spec, &spec) != nil ||
		!strings.HasPrefix(spec.Username, "mcm:") || uuid.Validate(spec.Claim) != nil {
		return Result{}, resource.ErrConfiguration
	}
	if len(in.Secrets) == 0 {
		return prepareCertificate(spec)
	}
	var secrets certificateSecrets
	if json.Unmarshal(in.Secrets, &secrets) != nil || secrets.Key == "" {
		return Result{}, resource.ErrConfiguration
	}
	if secrets.Certificate == "" {
		cert, err := c.issue(ctx, spec, secrets.Request)
		if err != nil {
			return Result{}, err
		}
		if len(cert) == 0 {
			return certificateResult(certificateStatus{Phase: "Signing"}, nil)
		}
		secrets.Certificate = string(cert)
		secrets.Request = ""
	}
	pair, err := tls.X509KeyPair([]byte(secrets.Certificate), []byte(secrets.Key))
	if err != nil {
		return Result{}, resource.ErrProvision
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA || leaf.Subject.CommonName != spec.Username ||
		!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageClientAuth) ||
		len(leaf.Subject.Organization) != 0 || time.Now().Before(leaf.NotBefore) ||
		!time.Now().Before(leaf.NotAfter) || leaf.NotAfter.After(spec.Deadline) {
		return Result{}, resource.ErrProvision
	}
	secrets.Kubeconfig, err = c.kubeconfig(spec.Username, secrets)
	if err != nil {
		return Result{}, err
	}
	return certificateResult(certificateStatus{
		Phase: "Issued", PublicName: spec.Username, ValidUntil: &leaf.NotAfter,
	}, &secrets)
}

func (c *cluster) kubeconfig(username string, s certificateSecrets) (json.RawMessage, error) {
	server := c.server
	if c.options.ClientServer != "" {
		server = c.options.ClientServer
	}
	cluster := map[string]any{"server": server}
	if len(c.caPEM) > 0 {
		// Do not forward arbitrary text or private PEM blocks from an
		// administrator-supplied CA bundle to a student.
		var bundle []byte
		for raw := c.caPEM; len(raw) > 0; {
			block, rest := pem.Decode(raw)
			if block == nil {
				break
			}
			raw = rest
			if block.Type != "CERTIFICATE" {
				continue
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				continue
			}
			bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})...)
		}
		if len(bundle) == 0 {
			return nil, resource.ErrConfiguration
		}
		cluster["certificate-authority-data"] = bundle
	}
	user := map[string]any{
		"client-certificate-data": []byte(s.Certificate),
		"client-key-data":         []byte(s.Key),
	}
	return json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Config",
		"clusters": []any{map[string]any{"name": "mcm", "cluster": cluster}},
		"users":    []any{map[string]any{"name": username, "user": user}},
		"contexts": []any{map[string]any{
			"name":    "mcm",
			"context": map[string]string{"cluster": "mcm", "user": username},
		}},
		"current-context": "mcm",
	})
}

func CertificateExpiry(status json.RawMessage) time.Time {
	var s certificateStatus
	if json.Unmarshal(status, &s) != nil || s.ValidUntil == nil {
		return time.Time{}
	}
	return *s.ValidUntil
}
