package resource

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound = errors.New("resource: not found")
	ErrConflict = errors.New("resource: conflict")
)

type Store interface {
	CreateResourceClass(ctx context.Context, rc ResourceClass) (ResourceClass, error)
	GetResourceClass(ctx context.Context, id int64) (ResourceClass, error)
	ListResourceClasses(ctx context.Context) ([]ResourceClass, error)
	UpdateResourceClass(ctx context.Context, rc ResourceClass) error
	DeleteResourceClass(ctx context.Context, id int64) error

	CreateResourceSet(ctx context.Context, rs ResourceSet) (ResourceSet, error)
	GetResourceSet(ctx context.Context, id int64) (ResourceSet, error)
	ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]ResourceSet, error)
	ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]ResourceSet, error)
	UpdateResourceSet(ctx context.Context, rs ResourceSet) error
	RenameResourceSet(ctx context.Context, courseID, id int64, name string) error
	RemoveResourceSet(ctx context.Context, courseID, id int64, opts Removal) error

	CreateResource(ctx context.Context, r Resource) (Resource, error)
	GetResource(ctx context.Context, id int64) (Resource, error)
	ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]Resource, error)
	UpdateResource(ctx context.Context, r Resource) error
	DeleteResource(ctx context.Context, id int64) error
}

// WorkStore persists desired state before any external operation.
// WithProvisioner serializes workers across processes without an open transaction.
type WorkStore interface {
	CachedCertificate(ctx context.Context, setID, studentID int64) (string, error)
	CacheCertificate(ctx context.Context, setID, studentID int64, expiration time.Time, ciphertext string) error
	ListProvisioners(context.Context) ([]ProvisionerInfo, error)
	CreateProvisioner(context.Context, ProvisionerRecord) (ProvisionerRecord, error)
	UpdateProvisioner(context.Context, ProvisionerRecord) error
	DeleteProvisioner(context.Context, int64) error
	GetProvisioner(context.Context, int64) (ProvisionerRecord, error)
	// A zero studentID denotes an authorized course manager.
	RequestDeletion(ctx context.Context, id, studentID int64, cascade bool) error
	RequestGrantReleases(ctx context.Context, cid int64, expected ReleasePlan) error
	ExpireGrants(context.Context, time.Time) error
	DueResources(context.Context, time.Time) ([]Resource, error)
	WithProvisioner(context.Context, int64, func() error) error
	SaveProgress(context.Context, Resource) error
}
