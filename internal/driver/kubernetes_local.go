package driver

import (
	"crypto/x509"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vsamtuc/mcm/pkg/resource"
)

const LocalKubernetesType = "kubernetes-local"

// LocalKubernetesFactory uses only pod identity. The endpoint, CA and
// credential paths cannot be supplied in a provisioner spec.
type LocalKubernetesFactory struct {
	directory string
}

func (LocalKubernetesFactory) Type() string            { return LocalKubernetesType }
func (LocalKubernetesFactory) Schema() json.RawMessage { return schemaFor[CertificateOptions]() }

func (LocalKubernetesFactory) ValidateConfig(_, raw json.RawMessage) error {
	var options CertificateOptions
	if json.Unmarshal(raw, &options) != nil {
		return resource.ErrProvisionerInput
	}
	return options.validate()
}

func (f LocalKubernetesFactory) identity() (server, tokenFile string, roots *x509.CertPool, err error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	number, e := strconv.ParseUint(port, 10, 16)
	if net.ParseIP(host) == nil || e != nil || number == 0 {
		return "", "", nil, resource.ErrUnhealthy
	}
	dir := f.directory
	if dir == "" {
		dir = "/var/run/secrets/kubernetes.io/serviceaccount"
	}
	tokenFile = filepath.Join(dir, "token")
	if _, e = readClusterToken(tokenFile); e != nil {
		return "", "", nil, resource.ErrUnhealthy
	}
	ca, e := os.ReadFile(filepath.Join(dir, "ca.crt"))
	roots = x509.NewCertPool()
	if e != nil || !roots.AppendCertsFromPEM(ca) {
		return "", "", nil, resource.ErrUnhealthy
	}
	return "https://" + net.JoinHostPort(host, port), tokenFile, roots, nil
}

func (f LocalKubernetesFactory) Available() bool {
	_, _, _, err := f.identity()
	return err == nil
}

func (f LocalKubernetesFactory) New(p resource.ProvisionerRecord) (Provisioner, error) {
	server, file, roots, err := f.identity()
	if err != nil {
		return nil, err
	}
	c := newCluster(p, server, roots)
	c.tokenFile = file
	if json.Unmarshal(p.Spec, &c.options) != nil {
		return nil, resource.ErrProvisionerInput
	}
	c.caPEM, err = os.ReadFile(filepath.Join(filepath.Dir(file), "ca.crt"))
	if err != nil {
		return nil, resource.ErrUnhealthy
	}
	return c, nil
}

func readClusterToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	token := strings.TrimSpace(string(raw))
	if err != nil || !bearerToken.MatchString(token) {
		return "", resource.ErrUnhealthy
	}
	return token, nil
}
