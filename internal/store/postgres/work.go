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

// A dependent expires no later than its prerequisites. Mark the whole
// expired subgraph atomically and let DueResources order the deletes.
func (s *Store) ExpireGrants(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE resources r SET desired_state='absent',
 phase='deleting',generation=r.generation+1,next_attempt=$1,last_updated=$1
 FROM resource_sets s WHERE s.id=r.resource_set_id AND s.expires_at <= $1
 AND r.desired_state='present'`, now)
	return err
}
