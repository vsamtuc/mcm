// Package keycloak implements the small subset of the Admin REST API used by MCM.
package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	delegation "github.com/vsamtuc/mcm/internal/auth"

	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/course"
)

type Directory struct {
	usersURL string
	client   *http.Client
}

func New(issuer, publicIssuer string) (*Directory, error) {
	u, err := url.Parse(strings.TrimSuffix(issuer, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid Keycloak directory configuration")
	}
	prefix, realm, ok := strings.Cut(u.Path, "/realms/")
	if !ok || realm == "" || strings.Contains(realm, "/") {
		return nil, errors.New("expected Keycloak issuer ending in /realms/{realm}")
	}
	u.Path = prefix + "/admin/realms/" + realm + "/users"
	u.RawPath = ""
	client, err := BackchannelClient(issuer, publicIssuer)
	if err != nil {
		return nil, err
	}
	return &Directory{usersURL: u.String(), client: client}, nil
}

type account struct {
	ID             string `json:"id"`
	Username       string `json:"username"`
	ServiceAccount string `json:"serviceAccountClientId"`
}

func (a account) human() bool {
	return a.ID != "" && a.Username != "" && a.ServiceAccount == "" && !strings.HasPrefix(a.Username, "service-account-")
}

type mapping struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Composite bool   `json:"composite,omitempty"`
}

type session struct {
	*Directory
	token string
}

// Recheck the actor's current realm mapping before every operation.
func (d *Directory) authorize(ctx context.Context, actor string) (*session, error) {
	token := delegation.AccessToken(ctx, actor)
	if token == "" {
		return nil, course.ErrUnauthenticated
	}
	s := &session{d, token}
	roles, err := s.roles(ctx, actor, "/composite")
	if errors.Is(err, application.ErrDirectoryUser) {
		return nil, course.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	if !slices.Contains(names(roles), "admin") {
		return nil, course.ErrForbidden
	}
	return s, nil
}

func (s *session) request(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, s.usersURL+path, body)
	if err != nil {
		return application.ErrDirectoryRequest
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return application.ErrDirectoryRequest
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return course.ErrUnauthenticated
	}
	if res.StatusCode == http.StatusForbidden {
		return course.ErrForbidden
	}
	if res.StatusCode == http.StatusNotFound {
		return application.ErrDirectoryUser
	}
	if out == nil && res.StatusCode == http.StatusNoContent {
		return nil
	}
	if out == nil || res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: status %d", application.ErrDirectoryRequest, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
		return application.ErrDirectoryRequest
	}
	return nil
}

func (s *session) roles(ctx context.Context, id, suffix string) ([]mapping, error) {
	var roles []mapping
	err := s.request(ctx, http.MethodGet, "/"+id+"/role-mappings/realm"+suffix, nil, &roles)
	return roles, err
}

func names(roles []mapping) []string {
	result := []string{}
	for _, r := range roles {
		if application.IsMCMRole(r.Name) {
			result = append(result, r.Name)
		}
	}
	slices.Sort(result)
	return result
}

func (d *Directory) Lookup(ctx context.Context, actor, username string) (application.DirectoryUser, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var result application.DirectoryUser
	s, err := d.authorize(ctx, actor)
	if err != nil {
		return result, err
	}
	var users []account
	err = s.request(ctx, http.MethodGet, "?exact=true&max=2&username="+url.QueryEscape(username), nil, &users)
	if err != nil {
		return result, err
	}
	if len(users) != 1 || !users[0].human() || !strings.EqualFold(users[0].Username, username) {
		return result, application.ErrDirectoryUser
	}
	u := users[0]
	direct, err := s.roles(ctx, u.ID, "")
	if err != nil {
		return result, err
	}
	effective, err := s.roles(ctx, u.ID, "/composite")
	if err != nil {
		return result, err
	}
	return application.DirectoryUser{ID: u.ID, Username: u.Username, Roles: names(effective), DirectRoles: names(direct)}, nil
}

func (d *Directory) SetRole(ctx context.Context, actor, id, role string, grant bool) error {
	if !application.IsMCMRole(role) {
		return application.ErrRoleInput
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s, err := d.authorize(ctx, actor)
	if err != nil {
		return err
	}
	var u account
	if err := s.request(ctx, http.MethodGet, "/"+id, nil, &u); err != nil {
		return err
	}
	if !u.human() || u.ID != id {
		return application.ErrDirectoryUser
	}
	direct, err := s.roles(ctx, id, "")
	if err != nil {
		return err
	}
	effective, err := s.roles(ctx, id, "/composite")
	if err != nil {
		return err
	}
	hasRole := slices.Contains(names(effective), role)
	if grant == hasRole {
		return nil
	}
	method := http.MethodDelete
	candidates := direct
	if grant {
		method = http.MethodPost
		candidates, err = s.roles(ctx, id, "/available")
		if err != nil {
			return err
		}
	}
	for _, r := range candidates {
		if r.Name != role {
			continue
		}
		// Only the infrastructure admin role may grant composite privileges.
		if r.ID == "" || (grant && r.Composite && role != "admin") {
			return application.ErrDirectoryRequest
		}
		payload, err := json.Marshal([]mapping{r})
		if err != nil {
			return err
		}
		if err := s.request(ctx, method, "/"+id+"/role-mappings/realm", bytes.NewReader(payload), nil); err != nil {
			return err
		}
		if !grant {
			remaining, err := s.roles(ctx, id, "/composite")
			if err != nil {
				return err
			}
			if slices.Contains(names(remaining), role) {
				return application.ErrInheritedRole
			}
		}
		return nil
	}
	if !grant {
		return application.ErrInheritedRole
	}
	return application.ErrDirectoryRequest
}
