package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/vsamtuc/mcm/internal/driver"
	appservice "github.com/vsamtuc/mcm/internal/service"
	memorystore "github.com/vsamtuc/mcm/internal/store/memory"
	pgstore "github.com/vsamtuc/mcm/internal/store/postgres"
	"github.com/vsamtuc/mcm/internal/transit"
	"github.com/vsamtuc/mcm/pkg/application"
)

const (
	// expectedSchemaVersion is the schema version this executable expects the database to be at.
	expectedSchemaVersion int64 = 13

	// schemaCheckTimeout is the maximum time to wait for the database schema verification.
	schemaCheckTimeout = 5 * time.Second
)

type App struct {
	log         *slog.Logger
	schemaReady atomic.Bool
	db          *sql.DB
	service     application.Service
	directory   application.RoleDirectory
	devel       bool
	stopWorkers context.CancelFunc
	workersDone chan struct{}
	workerErr   error
}

func New(logger *slog.Logger) *App {
	return &App{log: logger, devel: develModeEnabled()}
}

// SetRoleDirectory configures the optional Keycloak adapter before startup.
func (a *App) SetRoleDirectory(directory application.RoleDirectory) {
	a.directory = directory
}

func (a *App) Start(ctx context.Context) error {
	a.log.Info("starting app", "devel_mode", a.devel)
	a.schemaReady.Store(false)
	registry, err := driver.New(
		driver.Demo{}, driver.Namespace{}, driver.KubernetesCredentials{},
		driver.Role{}, driver.RoleBinding{},
	)
	if err != nil {
		return err
	}
	var vault appservice.SecretCipher
	addr, key, file := os.Getenv("MCM_BAO_ADDR"), os.Getenv("MCM_BAO_KEY"), os.Getenv("MCM_BAO_TOKEN_FILE")
	role, ca := os.Getenv("MCM_BAO_JWT_ROLE"), os.Getenv("MCM_BAO_CA_FILE")
	if addr != "" || key != "" || file != "" || role != "" || ca != "" {
		vault, err = transit.NewWithIdentity(addr, key, file, role, ca)
		if err != nil {
			return err
		}
	}
	if a.devel {
		st := memorystore.New()
		if err := registry.Sync(ctx, st); err != nil {
			return err
		}
		a.startWorkers(appservice.NewWithDrivers(st, a.directory, registry).WithSecrets(vault), registry.Provisioners)
		a.schemaReady.Store(true)
		return nil
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL env var is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open database connection: %w", err)
	}
	if err := a.ensureSchema(ctx, db); err != nil {
		_ = db.Close()
		return err
	}
	st := pgstore.New(db)
	if err := registry.Sync(ctx, st); err != nil {
		_ = db.Close()
		return err
	}
	a.db = db
	a.startWorkers(appservice.NewWithDrivers(st, a.directory, registry).WithSecrets(vault), registry.Provisioners)
	a.schemaReady.Store(true)
	return nil
}

func (a *App) startWorkers(s *appservice.Service, pool *driver.Provisioners) {
	a.service = s
	ctx, cancel := context.WithCancel(context.Background())
	a.stopWorkers = cancel
	a.workersDone = make(chan struct{})
	go func() {
		defer close(a.workersDone)
		s.RunWorkers(ctx)
		a.workerErr = pool.Close()
		if a.db != nil {
			a.workerErr = errors.Join(a.workerErr, a.db.Close())
		}
	}()
}

func (a *App) Stop(ctx context.Context) error {
	a.schemaReady.Store(false)
	if a.stopWorkers == nil {
		return nil
	}
	a.stopWorkers()
	select {
	case <-a.workersDone:
		return a.workerErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Inspects schema_migrations and verifies the
// deployed version matches expectations. The expected version is defined
// by expectedSchemaVersion constant.
func (a *App) ensureSchema(parent context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("database handle is nil")
	}
	ctx, cancel := context.WithTimeout(parent, schemaCheckTimeout)
	defer cancel()

	var version int64
	var dirty bool
	row := db.QueryRowContext(ctx, `
		SELECT version, dirty
		FROM schema_migrations
		ORDER BY version DESC
		LIMIT 1`)
	switch err := row.Scan(&version, &dirty); {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("schema_migrations table is empty; expected version %d", expectedSchemaVersion)
	case err != nil:
		return fmt.Errorf("read schema version: %w", err)
	}

	if dirty {
		return errors.New("database schema is marked dirty; rerun migrations to clear it")
	}

	if version != expectedSchemaVersion {
		return fmt.Errorf("schema version mismatch: db=%d expected=%d", version, expectedSchemaVersion)
	}

	a.log.Info("schema verified", "version", version)
	return nil
}

// SchemaReady returns true once ensureSchema completes successfully.
func (a *App) SchemaReady() bool {
	return a.schemaReady.Load()
}

// Service exposes the application service for HTTP handlers.
func (a *App) Service() application.Service {
	return a.service
}

// DevelMode reports whether the application is running with development shortcuts.
func (a *App) DevelMode() bool {
	return a.devel
}

func develModeEnabled() bool {
	val := strings.ToLower(strings.TrimSpace(os.Getenv("MCM_DEVEL_MODE")))
	return val == "1" || val == "true" || val == "yes" || val == "on"
}
