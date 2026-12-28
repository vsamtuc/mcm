package service

import (
	"context"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/store"
)

func NewWithDirectory(st store.Store, directory application.RoleDirectory) *Service {
	svc := New(st)
	svc.directory = directory
	return svc
}

func (s *Service) roleAdmin(ctx context.Context) (string, error) {
	if err := requireAdmin(ctx); err != nil {
		return "", err
	}
	actor, _ := auth.UserFrom(ctx)
	if s.directory == nil {
		return "", application.ErrDirectoryUnavailable
	}
	if !canonicalID(actor.Subject) {
		return "", course.ErrForbidden
	}
	return actor.Subject, nil
}

func canonicalID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

func (s *Service) LookupUser(ctx context.Context, username string) (application.DirectoryUser, error) {
	actor, err := s.roleAdmin(ctx)
	if err != nil {
		return application.DirectoryUser{}, err
	}
	username = strings.TrimSpace(username)
	if username == "" || len(username) > 255 {
		return application.DirectoryUser{}, application.ErrRoleInput
	}
	return s.directory.Lookup(ctx, actor, username)
}

func (s *Service) SetUserRole(ctx context.Context, id, role string, grant bool) error {
	actor, err := s.roleAdmin(ctx)
	if err != nil {
		return err
	}
	if !canonicalID(id) || !application.IsMCMRole(role) {
		return application.ErrRoleInput
	}
	if !grant {
		if role == "student" {
			return application.ErrInheritedRole
		}
		if actor == id && role == "admin" {
			return application.ErrSelfDemotion
		}
	}
	err = s.directory.SetRole(ctx, actor, id, role, grant)
	slog.Info("MCM role mapping", "actor", actor, "target", id, "role", role, "grant", grant, "success", err == nil)
	return err
}
