package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// Aggregate names on read without multiplying result rows.
const setBindings = `(SELECT jsonb_object_agg(name,prerequisite_id) FROM set_dependencies WHERE set_id=resource_sets.id)`
const grantBindings = `(SELECT jsonb_object_agg(name,prerequisite_id) FROM grant_dependencies WHERE grant_id=resources.id)`

type bindings struct{ dst *resource.Bindings }

func (b bindings) Scan(src any) error {
	if src == nil {
		*b.dst = nil
		return nil
	}
	switch raw := src.(type) {
	case []byte:
		return json.Unmarshal(raw, b.dst)
	case string:
		return json.Unmarshal([]byte(raw), b.dst)
	}
	return resource.ErrDependency
}

// Acquisition and release take the course lock before inspecting the graph.
// Lock prerequisite rows until their bindings commit.
func bindGrants(ctx context.Context, tx *sql.Tx, set resource.ResourceSet, r *resource.Resource, sid, tid int64) (map[string]resource.Resource, error) {
	var candidates []resource.Resource
	if len(set.Dependencies) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT r.id,r.resource_set_id,r.resource_class_id,r.owner_id,COALESCE(r.team_id,0),r.spec,r.status,r.desired_state,r.phase
 FROM resources r JOIN resource_sets s ON s.id=r.resource_set_id
 WHERE s.course_id=$1 AND NOT s.deleting AND (
 (s.owner_type='Student' AND r.owner_id=$2) OR
 (s.owner_type='Team' AND r.owner_id=$4) OR
 (s.owner_type='StudentInTeam' AND r.owner_id=$2 AND r.team_id=$4))
 AND r.resource_set_id IN (SELECT prerequisite_id FROM set_dependencies WHERE set_id=$3)
 AND r.phase='active' AND r.desired_state='present' ORDER BY r.id FOR SHARE OF r`, set.CourseID, sid, r.ResourceSetID, tid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var dep resource.Resource
			if err = rows.Scan(&dep.ID, &dep.ResourceSetID, &dep.ResourceClassID, &dep.OwnerID, &dep.TeamID, &dep.Spec, &dep.Status, &dep.DesiredState, &dep.Phase); err != nil {
				return nil, err
			}
			candidates = append(candidates, dep)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	ids, deps, err := resource.Resolve(set.Dependencies, candidates)
	r.Dependencies = ids
	return deps, err
}

func (s *Store) RequestDeletion(ctx context.Context, id, studentID int64, cascade bool) error {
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
	// Read membership after locking the course so a concurrent withdrawal
	// or replacement cannot leave a stale authorization decision.
	if studentID != 0 {
		if cascade {
			return course.ErrForbidden
		}
		var allowed bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM resources r JOIN resource_sets s ON s.id=r.resource_set_id
 JOIN course_enrollments e ON e.course_id=s.course_id AND e.student_id=$2
 WHERE r.id=$1 AND s.course_id=$3 AND (
 (s.owner_type='Student' AND r.owner_id=$2) OR EXISTS (
 SELECT FROM teams t JOIN team_memberships m ON m.team_id=t.id
 WHERE t.course_id=s.course_id AND t.status='finalized' AND m.student_id=$2
 AND ((s.owner_type='Team' AND t.id=r.owner_id)
 OR (s.owner_type='StudentInTeam' AND r.owner_id=$2 AND t.id=r.team_id))
 )))`, id, studentID, cid).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return course.ErrForbidden
		}
	}
	if !cascade {
		var blocked bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM grant_dependencies WHERE prerequisite_id=$1)", id).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return resource.ErrDependents
		}
	}
	// UNION deduplicates diamonds. Keep in-flight retry schedules intact.
	_, err = tx.ExecContext(ctx, `WITH RECURSIVE affected(id) AS (
 SELECT $1::bigint UNION SELECT d.grant_id FROM grant_dependencies d JOIN affected a ON d.prerequisite_id=a.id WHERE $2
 )
 UPDATE resources SET desired_state='absent',phase='deleting',generation=generation+1,next_attempt=now(),last_updated=now()
 WHERE id IN (SELECT id FROM affected) AND desired_state='present'`, id, cascade)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// A membership can only have dependents on that membership. A withdrawal
// additionally invalidates personal grants. Shared team grants survive.
func reclaimStudent(ctx context.Context, tx *sql.Tx, cid, sid, tid int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE resources r SET desired_state='absent',phase='deleting',generation=generation+1,next_attempt=now(),last_updated=now()
 FROM resource_sets s WHERE s.id=r.resource_set_id AND s.course_id=$1 AND r.owner_id=$2 AND r.desired_state='present'
 AND (($3::bigint=0 AND s.owner_type='Student') OR (s.owner_type='StudentInTeam' AND ($3=0 OR r.team_id=$3)))`, cid, sid, tid)
	return err
}

// Serialize with acquisitions and lock the confirmed rows against expiration.
// Grants already being released retain their retry schedules.
func (s *Store) RequestGrantReleases(ctx context.Context, cid int64, expected resource.ReleasePlan) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockedCourse(ctx, tx, cid); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.id FROM resources r JOIN resource_sets s ON s.id=r.resource_set_id
 WHERE s.course_id=$1 AND s.owner_type IN ('Student','Team','StudentInTeam')
 AND r.desired_state='present' ORDER BY r.id FOR UPDATE OF r`, cid)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if resource.ReleaseSnapshot(cid, ids) != expected {
		return resource.ErrGrantsChanged
	}
	if _, err = tx.ExecContext(ctx, `UPDATE resources SET desired_state='absent',phase='deleting',
 generation=generation+1,next_attempt=now(),last_updated=now() WHERE id=ANY($1)`, ids); err != nil {
		return err
	}
	return tx.Commit()
}
