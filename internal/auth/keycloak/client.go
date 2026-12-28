package keycloak

import (
	"errors"
	"net/http"
	"net/url"
)

// BackchannelClient keeps the configured network destination. When Keycloak
// uses dynamic hostnames in Minikube, token exchange and Admin REST must
// see the same public Host or the Admin API audience differs from the issuer.
func BackchannelClient(issuer, publicIssuer string) (*http.Client, error) {
	internal, err := url.Parse(issuer)
	if err != nil || internal.Host == "" {
		return nil, errors.New("invalid Keycloak issuer")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if publicIssuer == "" || issuer == publicIssuer {
		return client, nil
	}
	public, err := url.Parse(publicIssuer)
	if err != nil || public.Host == "" || public.User != nil {
		return nil, errors.New("invalid public Keycloak issuer")
	}
	if internal.Scheme == "http" && public.Scheme == "http" {
		client.Transport = publicHostTransport{internal.Host, public.Host}
	}
	return client, nil
}

type publicHostTransport struct{ internal, public string }

func (t publicHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != t.internal || req.URL.Scheme != "http" {
		return nil, errors.New("unexpected Keycloak destination")
	}
	r := req.Clone(req.Context())
	r.Host = t.public
	return http.DefaultTransport.RoundTrip(r)
}
