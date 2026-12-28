package application

import (
	"context"
	"errors"
)

var (
	ErrDirectoryUnavailable = errors.New("role management is not configured")
	ErrDirectoryRequest     = errors.New("identity provider request failed")
	ErrDirectoryUser        = errors.New("user not found")
	ErrRoleInput            = errors.New("invalid username, user ID or MCM role")
	ErrInheritedRole        = errors.New("role is inherited and cannot be removed directly")
	ErrSelfDemotion         = errors.New("cannot remove your own admin role")
)

// DirectoryUser identifies a Keycloak account independently of local academic profiles.
type DirectoryUser struct {
	ID          string   `json:"id"`
	Username    string   `json:"username"`
	Roles       []string `json:"roles"`
	DirectRoles []string `json:"direct_roles"`
}

func IsMCMRole(name string) bool {
	return name == "student" || name == "professor" || name == "admin"
}

// RoleDirectory rechecks the actor's current admin mapping using the caller's verified access token.
type RoleDirectory interface {
	Lookup(ctx context.Context, actor, username string) (DirectoryUser, error)
	SetRole(ctx context.Context, actor, id, role string, grant bool) error
}
