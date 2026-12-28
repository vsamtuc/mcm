// Package auth keeps delegated credentials separate from serializable user data.
package auth

import "context"

type tokenKey struct{}
type credential struct{ subject, token string }

// WithAccessToken is called after validating a Keycloak access token.
func WithAccessToken(ctx context.Context, subject, token string) context.Context {
	return context.WithValue(ctx, tokenKey{}, credential{subject, token})
}

func AccessToken(ctx context.Context, subject string) string {
	c, ok := ctx.Value(tokenKey{}).(credential)
	if !ok || subject == "" || c.subject != subject {
		return ""
	}
	return c.token
}
