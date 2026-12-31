package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Store) GetProvisioner(ctx context.Context, id int64) (resource.ProvisionerRecord, error) {
	var p resource.ProvisionerRecord
	err := s.db.QueryRowContext(ctx, "SELECT id,name,type,spec FROM provisioners WHERE id=$1", id).Scan(&p.ID, &p.Name, &p.Type, &p.Spec)
	if errors.Is(err, sql.ErrNoRows) {
		return p, resource.ErrNotFound
	}
	return p, err
}

func (s *Store) DueResources(ctx context.Context, now time.Time) ([]resource.Resource, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON (s.provisioner_id) r.id,r.resource_set_id
 FROM resources r JOIN resource_sets s ON r.resource_set_id=s.id
 WHERE r.next_attempt <= $1 AND (r.desired_state!='absent' OR NOT EXISTS
 (SELECT FROM grant_dependencies d WHERE d.prerequisite_id=r.id)) ORDER BY s.provisioner_id,r.next_attempt,r.id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []resource.Resource
	for rows.Next() {
		var r resource.Resource
		if err := rows.Scan(&r.ID, &r.ResourceSetID); err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	return items, rows.Err()
}
func (s *Store) SaveProgress(ctx context.Context, r resource.Resource) error {
	// A concurrent release supersedes an in-flight Apply. Keep its returned
	// status for cleanup, but never undo the newer deletion request.
	_, err := s.db.ExecContext(ctx, `UPDATE resources SET status=$2,secrets_ciphertext=NULLIF($6,''),
 phase=CASE WHEN generation=$5 THEN $3 ELSE phase END,
 next_attempt=CASE WHEN generation=$5 THEN $4 ELSE next_attempt END,
 last_updated=now() WHERE id=$1`, r.ID, r.Status, r.Phase, r.NextAttempt, r.Generation, r.SecretsCiphertext)
	return err
}

// Negative advisory keys are reserved for provisioner IDs. A session lock
// spans the external call. Never return a possibly locked session to the pool.
func (s *Store) WithProvisioner(ctx context.Context, id int64, fn func() error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var locked bool
	if err = conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", -id).Scan(&locked); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return err
	}
	if !locked {
		return nil
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var unlocked bool
		if err := conn.QueryRowContext(cleanup, "SELECT pg_advisory_unlock($1)", -id).Scan(&unlocked); err != nil || !unlocked {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return fn()
}

// A signer can shorten the lifetime of a single certificate. Follow
// concrete grant edges, leaving other students and shared roles intact.
// Include pending removals so a grant committed during an expiry scan is
// picked up by the next pass. DueResources enforces reverse deletion order.
func (s *Store) ExpireGrants(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
 WITH RECURSIVE purge AS (
   DELETE FROM kubernetes_certificate_cache WHERE expires_at <= $1
   RETURNING resource_set_id, student_id
 ), affected(id) AS (
   SELECT r.id FROM resources r JOIN resource_sets s ON s.id=r.resource_set_id
   WHERE r.desired_state='absent' OR s.expires_at <= $1
      OR (r.phase='active' AND EXISTS (
        SELECT FROM purge WHERE resource_set_id=r.resource_set_id AND student_id=r.owner_id))
   UNION
   SELECT d.grant_id FROM grant_dependencies d JOIN affected a ON d.prerequisite_id=a.id
 )
 UPDATE resources SET desired_state='absent', phase='deleting',
 generation=generation+1, next_attempt=$1, last_updated=$1
 WHERE desired_state='present' AND id IN (SELECT id FROM affected)`, now)
	return err
}

func (s *Store) CachedCertificate(ctx context.Context, setID, studentID int64) (string, error) {
	var ciphertext string
	err := s.db.QueryRowContext(ctx, `
 SELECT ciphertext FROM kubernetes_certificate_cache
 WHERE resource_set_id=$1 AND student_id=$2 AND expires_at>now()`, setID, studentID).Scan(&ciphertext)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ciphertext, err
}

func (s *Store) CacheCertificate(
	ctx context.Context, setID, studentID int64, expiration time.Time, ciphertext string,
) error {
	_, err := s.db.ExecContext(ctx, `
 INSERT INTO kubernetes_certificate_cache (resource_set_id,student_id,expires_at,ciphertext)
 VALUES ($1,$2,$3,$4)
 ON CONFLICT (resource_set_id,student_id) DO UPDATE
 SET expires_at=excluded.expires_at, ciphertext=excluded.ciphertext`, setID, studentID, expiration, ciphertext)
	return err
}
