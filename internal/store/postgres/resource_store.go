package postgres

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

type ResourceStore struct {
	db *sql.DB
}

func NewResourceStore(db *sql.DB) *ResourceStore {
	return &ResourceStore{db: db}
}

func (s *ResourceStore) CreateResourceClass(ctx context.Context, rc resource.ResourceClass) (resource.ResourceClass, error) {
	err := s.db.QueryRowContext(ctx, `
        INSERT INTO resource_classes (name, version, description)
        VALUES ($1, $2, $3)
        RETURNING id`,
		rc.Name, rc.Version, rc.Description,
	).Scan(&rc.ID)
	return rc, err
}

func (s *ResourceStore) GetResourceClass(ctx context.Context, id int64) (resource.ResourceClass, error) {
	var rc resource.ResourceClass
	err := s.db.QueryRowContext(ctx, `
        SELECT id, name, version, description
        FROM resource_classes
        WHERE id = $1`, id,
	).Scan(&rc.ID, &rc.Name, &rc.Version, &rc.Description)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ResourceClass{}, resource.ErrNotFound
	}
	return rc, err
}

func (s *ResourceStore) ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, name, version, description
        FROM resource_classes
        ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []resource.ResourceClass
	for rows.Next() {
		var rc resource.ResourceClass
		if err := rows.Scan(&rc.ID, &rc.Name, &rc.Version, &rc.Description); err != nil {
			return nil, err
		}
		out = append(out, rc)
	}
	return out, rows.Err()
}

func (s *ResourceStore) UpdateResourceClass(ctx context.Context, rc resource.ResourceClass) error {
	res, err := s.db.ExecContext(ctx, `
        UPDATE resource_classes
        SET name = $1, version = $2, description = $3
        WHERE id = $4`,
		rc.Name, rc.Version, rc.Description, rc.ID,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return resource.ErrNotFound
	}
	return nil
}

func (s *ResourceStore) DeleteResourceClass(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `
        DELETE FROM resource_classes
        WHERE id = $1`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return resource.ErrNotFound
	}
	return nil
}

func (s *ResourceStore) CreateResourceSet(ctx context.Context, rs resource.ResourceSet) (resource.ResourceSet, error) {
	if rs.Spec == nil {
		rs.Spec = []byte("{}")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return resource.ResourceSet{}, err
	}
	defer tx.Rollback()
	created, err := insertSet(ctx, tx, rs)
	if err != nil {
		return resource.ResourceSet{}, err
	}
	return created, tx.Commit()
}

func insertSet(ctx context.Context, tx *sql.Tx, rs resource.ResourceSet) (resource.ResourceSet, error) {
	if _, err := lockedCourse(ctx, tx, rs.CourseID); err != nil {
		return resource.ResourceSet{}, err
	}
	// Only an existing, live set can be a prerequisite. Edges are never
	// added to existing sets, so cycles cannot be constructed.
	for _, id := range rs.Dependencies {
		var target resource.ResourceSet
		err := tx.QueryRowContext(ctx, "SELECT owner_type,spec,expires_at FROM resource_sets WHERE course_id=$1 AND id=$2 AND NOT deleting FOR SHARE", rs.CourseID, id).Scan(&target.OwnerType, &target.Spec, &target.ExpiresAt)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !rs.OwnerType.CanUse(target.OwnerType) {
			return resource.ResourceSet{}, resource.ErrDependency
		}
		if err != nil {
			return resource.ResourceSet{}, err
		}
		rs.BoundBy(target)
		if limit, err := target.OwnerLimit(); err != nil || limit != 1 {
			return resource.ResourceSet{}, resource.ErrAmbiguous
		}
	}
	if rs.ExpiredAt(time.Now()) {
		return resource.ResourceSet{}, resource.ErrExpired
	}
	if rs.Name == "" {
		name, err := defaultSetName(ctx, tx, rs)
		if err != nil {
			return resource.ResourceSet{}, err
		}
		rs.Name = name
	}
	err := tx.QueryRowContext(ctx, `
        INSERT INTO resource_sets (course_id, resource_class_id, owner_type, spec, provisioner_id, expires_at,name)
        VALUES ($1, $2, $3, $4, $5, $6,$7)
        ON CONFLICT (course_id,name) DO NOTHING
        RETURNING id, created_at, last_updated`,
		rs.CourseID, rs.ResourceClassID, rs.OwnerType, rs.Spec, rs.ProvisionerID, rs.ExpiresAt, rs.Name,
	).Scan(&rs.ID, &rs.CreatedAt, &rs.LastUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ResourceSet{}, resource.ErrSetName
	}
	if err != nil {
		return resource.ResourceSet{}, err
	}
	for name, id := range rs.Dependencies {
		if _, err = tx.ExecContext(ctx, "INSERT INTO set_dependencies(set_id,name,prerequisite_id) VALUES($1,$2,$3)", rs.ID, name, id); err != nil {
			return resource.ResourceSet{}, err
		}
	}
	return rs, nil
}

func (s *ResourceStore) GetResourceSet(ctx context.Context, id int64) (resource.ResourceSet, error) {
	var rs resource.ResourceSet
	err := s.db.QueryRowContext(ctx, `
        SELECT id, name, course_id, resource_class_id, owner_type, spec, provisioner_id, expires_at, deleting, created_at, last_updated,`+setBindings+`
        FROM resource_sets
        WHERE id = $1`, id,
	).Scan(&rs.ID, &rs.Name, &rs.CourseID, &rs.ResourceClassID, &rs.OwnerType, &rs.Spec, &rs.ProvisionerID, &rs.ExpiresAt, &rs.Deleting, &rs.CreatedAt, &rs.LastUpdated, bindings{&rs.Dependencies})
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ResourceSet{}, resource.ErrNotFound
	}
	return rs, err
}

func (s *ResourceStore) ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, name, course_id, resource_class_id, owner_type, spec, provisioner_id, expires_at, deleting, created_at, last_updated,`+setBindings+`,
        (SELECT count(*) FROM resources r WHERE r.resource_set_id=resource_sets.id)
        FROM resource_sets
        WHERE course_id = $1
        ORDER BY id`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []resource.ResourceSet
	for rows.Next() {
		var rs resource.ResourceSet
		if err := rows.Scan(&rs.ID, &rs.Name, &rs.CourseID, &rs.ResourceClassID, &rs.OwnerType, &rs.Spec, &rs.ProvisionerID, &rs.ExpiresAt, &rs.Deleting, &rs.CreatedAt, &rs.LastUpdated, bindings{&rs.Dependencies}, &rs.AllocationCount); err != nil {
			return nil, err
		}
		out = append(out, rs)
	}
	return out, rows.Err()
}

func (s *ResourceStore) ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, name, course_id, resource_class_id, owner_type, spec, provisioner_id, expires_at, deleting, created_at, last_updated,`+setBindings+`
        FROM resource_sets
        WHERE resource_class_id = $1
        ORDER BY id`, resourceClassID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []resource.ResourceSet
	for rows.Next() {
		var rs resource.ResourceSet
		if err := rows.Scan(&rs.ID, &rs.Name, &rs.CourseID, &rs.ResourceClassID, &rs.OwnerType, &rs.Spec, &rs.ProvisionerID, &rs.ExpiresAt, &rs.Deleting, &rs.CreatedAt, &rs.LastUpdated, bindings{&rs.Dependencies}); err != nil {
			return nil, err
		}
		out = append(out, rs)
	}
	return out, rows.Err()
}

// Both creation and rename lock the course before choosing a name.
func defaultSetName(ctx context.Context, tx *sql.Tx, rs resource.ResourceSet) (string, error) {
	var class resource.ResourceClass
	err := tx.QueryRowContext(ctx, "SELECT name FROM resource_classes WHERE id=$1", rs.ResourceClassID).Scan(&class.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", resource.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM resource_sets WHERE course_id=$1", rs.CourseID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	used := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return "", err
		}
		used[name] = true
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return class.ResolveSetName("", used)
}

func (s *ResourceStore) RenameResourceSet(ctx context.Context, cid, id int64, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockedCourse(ctx, tx, cid); err != nil {
		return err
	}
	var deleting, duplicate bool
	err = tx.QueryRowContext(ctx, `
 SELECT deleting,EXISTS(SELECT FROM resource_sets WHERE course_id=$1 AND id<>$2 AND name=$3)
 FROM resource_sets WHERE course_id=$1 AND id=$2 FOR UPDATE`, cid, id, name).Scan(&deleting, &duplicate)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ErrNotFound
	}
	if err != nil {
		return err
	}
	if deleting {
		return resource.ErrSetDeleting
	}
	if duplicate {
		return resource.ErrSetName
	}
	if _, err = tx.ExecContext(ctx, "UPDATE resource_sets SET name=$1,last_updated=now() WHERE id=$2", name, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *ResourceStore) UpdateResourceSet(ctx context.Context, rs resource.ResourceSet) error {
	if rs.Spec == nil {
		rs.Spec = []byte("{}")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockedCourse(ctx, tx, rs.CourseID); err != nil {
		return err
	}
	var old resource.Bindings
	var referenced bool
	err = tx.QueryRowContext(ctx, `SELECT `+setBindings+`,EXISTS(SELECT FROM set_dependencies WHERE prerequisite_id=$1)
 FROM resource_sets WHERE id=$1 AND course_id=$2 AND resource_class_id=$3 AND provisioner_id=$4 AND owner_type=$5 AND NOT deleting FOR UPDATE`, rs.ID, rs.CourseID, rs.ResourceClassID, rs.ProvisionerID, rs.OwnerType).Scan(bindings{&old}, &referenced)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ErrNotFound
	}
	if err != nil {
		return err
	}
	if !maps.Equal(old, rs.Dependencies) {
		return resource.ErrDependency
	}
	if limit, err := rs.OwnerLimit(); referenced && (err != nil || limit != 1) {
		return resource.ErrAmbiguous
	}
	if _, err = tx.ExecContext(ctx, "UPDATE resource_sets SET spec=$2,last_updated=now() WHERE id=$1", rs.ID, rs.Spec); err != nil {
		return err
	}
	return tx.Commit()
}

// Course locking serializes graph changes, acquisitions and cleanup.
func (s *ResourceStore) RemoveResourceSet(ctx context.Context, cid, id int64, opts resource.Removal) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockedCourse(ctx, tx, cid); err != nil {
		if errors.Is(err, course.ErrNotFound) {
			return resource.ErrNotFound
		}
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,owner_type,deleting,`+setBindings+`,
 (SELECT count(*) FROM resources WHERE resource_set_id=resource_sets.id)
 FROM resource_sets WHERE course_id=$1 ORDER BY id FOR UPDATE`, cid)
	if err != nil {
		return err
	}
	defer rows.Close()
	var sets []resource.ResourceSet
	for rows.Next() {
		var row resource.ResourceSet
		if err = rows.Scan(&row.ID, &row.OwnerType, &row.Deleting, bindings{&row.Dependencies}, &row.AllocationCount); err != nil {
			return err
		}
		if row.ID == id {
			if !row.OwnerType.Supported() {
				return resource.ErrNotFound
			}
			if row.Deleting {
				return nil
			}
		}
		sets = append(sets, row)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	plan := resource.Plan(id, sets)
	if err = plan.Check(opts); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE resource_sets SET deleting=true,last_updated=now() WHERE id=ANY($1)", plan.IDs); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE resources SET desired_state='absent',phase='deleting',generation=generation+1,
 next_attempt=now(),last_updated=now() WHERE resource_set_id=ANY($1) AND desired_state='present'`, plan.IDs); err != nil {
		return err
	}
	if err = pruneSets(ctx, tx, cid); err != nil {
		return err
	}
	return tx.Commit()
}
func pruneSets(ctx context.Context, tx *sql.Tx, cid int64) error {
	for {
		res, err := tx.ExecContext(ctx, `DELETE FROM resource_sets s WHERE s.course_id=$1 AND s.deleting
 AND NOT EXISTS(SELECT FROM resources WHERE resource_set_id=s.id)
 AND NOT EXISTS(SELECT FROM set_dependencies WHERE prerequisite_id=s.id)`, cid)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
	}
}

func (s *ResourceStore) CreateResource(ctx context.Context, r resource.Resource) (resource.Resource, error) {
	if r.Spec == nil {
		r.Spec = []byte("{}")
	}
	if r.Status == nil {
		r.Status = []byte("{}")
	}

	err := s.db.QueryRowContext(ctx, `
        INSERT INTO resources (resource_set_id, resource_class_id, owner_id, spec, status)
        SELECT $1, rs.resource_class_id, NULLIF($4::bigint, 0), $2, $3
        FROM resource_sets rs
        WHERE rs.id = $1 AND NOT rs.deleting AND (rs.expires_at IS NULL OR rs.expires_at>clock_timestamp()) AND NOT EXISTS(SELECT FROM set_dependencies WHERE set_id=rs.id) FOR SHARE
        RETURNING id, resource_class_id, created_at, last_updated`,
		r.ResourceSetID, r.Spec, r.Status, r.OwnerID,
	).Scan(&r.ID, &r.ResourceClassID, &r.CreatedAt, &r.LastUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.Resource{}, resource.ErrNotFound
	}
	return r, err
}

func (s *ResourceStore) GetResource(ctx context.Context, id int64) (resource.Resource, error) {
	var r resource.Resource
	err := s.db.QueryRowContext(ctx, `
        SELECT id, resource_set_id, resource_class_id, COALESCE(owner_id, 0), COALESCE(team_id,0),spec, status, COALESCE(secrets_ciphertext,''),desired_state,phase,generation,next_attempt, created_at, last_updated,`+grantBindings+`, EXISTS(SELECT FROM grant_dependencies WHERE prerequisite_id=resources.id)
        FROM resources
        WHERE id = $1`, id,
	).Scan(&r.ID, &r.ResourceSetID, &r.ResourceClassID, &r.OwnerID, &r.TeamID, &r.Spec, &r.Status, &r.SecretsCiphertext, &r.DesiredState, &r.Phase, &r.Generation, &r.NextAttempt, &r.CreatedAt, &r.LastUpdated, bindings{&r.Dependencies}, &r.HasDependents)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.Resource{}, resource.ErrNotFound
	}
	return r, err
}

func (s *ResourceStore) ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, resource_set_id, resource_class_id, COALESCE(owner_id, 0), COALESCE(team_id,0),spec, status, COALESCE(secrets_ciphertext,''),desired_state,phase,generation,next_attempt, created_at, last_updated,`+grantBindings+`, EXISTS(SELECT FROM grant_dependencies WHERE prerequisite_id=resources.id)
        FROM resources
        WHERE resource_set_id = $1
        ORDER BY id`, resourceSetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []resource.Resource
	for rows.Next() {
		var r resource.Resource
		if err := rows.Scan(&r.ID, &r.ResourceSetID, &r.ResourceClassID, &r.OwnerID, &r.TeamID, &r.Spec, &r.Status, &r.SecretsCiphertext, &r.DesiredState, &r.Phase, &r.Generation, &r.NextAttempt, &r.CreatedAt, &r.LastUpdated, bindings{&r.Dependencies}, &r.HasDependents); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *ResourceStore) UpdateResource(ctx context.Context, r resource.Resource) error {
	if r.Spec == nil {
		r.Spec = []byte("{}")
	}
	if r.Status == nil {
		r.Status = []byte("{}")
	}

	err := s.db.QueryRowContext(ctx, `
        UPDATE resources
        SET spec = $1,
            status = $2,
            last_updated = NOW()
        WHERE id = $3
        RETURNING resource_set_id, resource_class_id, created_at, last_updated`,
		r.Spec, r.Status, r.ID,
	).Scan(&r.ResourceSetID, &r.ResourceClassID, &r.CreatedAt, &r.LastUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ErrNotFound
	}
	return err
}

// Commit the final grant and set deletions together. Lock the parent first
// so concurrent set removal and individual releases cannot strand an empty set.
func (s *ResourceStore) DeleteResource(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cid int64
	err = tx.QueryRowContext(ctx, `SELECT c.id FROM courses c JOIN resource_sets s ON s.course_id=c.id
 JOIN resources r ON r.resource_set_id=s.id WHERE r.id=$1 FOR UPDATE OF c`, id).Scan(&cid)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM resources WHERE id=$1", id); err != nil {
		return err
	}
	if err = pruneSets(ctx, tx, cid); err != nil {
		return err
	}
	return tx.Commit()
}

// EnsureResourceClass serializes startup across replicas. Historical schemas
// permit duplicate names, so refuse ambiguous versions without deleting data.
func (s *Store) EnsureResourceClass(ctx context.Context, c resource.ResourceClass) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "LOCK TABLE resource_classes IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE resource_classes SET description=$3 WHERE name=$1 AND version=$2", c.Name, c.Version, c.Description)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	switch count {
	case 0:
		if _, err = tx.ExecContext(ctx, "INSERT INTO resource_classes(name,version,description) VALUES ($1,$2,$3)", c.Name, c.Version, c.Description); err != nil {
			return err
		}
	case 1:
	default:
		return resource.ErrConflict
	}
	return tx.Commit()
}
