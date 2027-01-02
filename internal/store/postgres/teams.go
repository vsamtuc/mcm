package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

type teamReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readTeams(ctx context.Context, db teamReader, cid int64) ([]course.Team, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.name,t.status,t.created_at,t.finalized_at,t.disbanded_at,t.min_team_size,t.max_team_size,
 (SELECT json_agg(student_id ORDER BY student_id) FROM team_memberships WHERE team_id=t.id AND ready_at IS NOT NULL),
 (SELECT json_agg(student_id ORDER BY student_id) FROM team_memberships WHERE team_id=t.id),
 (SELECT json_agg((payload->>'student_id')::bigint ORDER BY (payload->>'student_id')::bigint)
 FROM team_change_requests WHERE team_id=t.id AND request_type='invite' AND status='pending')
 FROM teams t WHERE course_id=$1 ORDER BY t.id`, cid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	teams := make([]course.Team, 0)
	for rows.Next() {
		t := course.Team{CourseID: cid}
		var members, invites, ready []byte
		if err := rows.Scan(&t.ID, &t.Name, &t.Status, &t.CreatedAt, &t.FinalizedAt, &t.DisbandedAt,
			&t.MinTeamSize, &t.MaxTeamSize, &ready, &members, &invites); err != nil {
			return nil, err
		}
		if ready != nil {
			if err := json.Unmarshal(ready, &t.Ready); err != nil {
				return nil, err
			}
		}
		if members != nil {
			if err := json.Unmarshal(members, &t.Members); err != nil {
				return nil, err
			}
		}
		if invites != nil {
			if err := json.Unmarshal(invites, &t.Invitations); err != nil {
				return nil, err
			}
		}
		teams = append(teams, t)
	}
	return teams, rows.Err()
}

func (s *Store) ListTeams(ctx context.Context, cid int64) ([]course.Team, error) {
	return readTeams(ctx, s.db, cid)
}

// Withdrawal cancels the student's invitations and any offers from teams left empty.
func cancelInvites(ctx context.Context, tx *sql.Tx, cid, sid int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE team_change_requests r SET status='cancelled',reviewed_at=now()
 FROM teams t WHERE t.id=r.team_id AND t.course_id=$1 AND r.request_type='invite' AND r.status='pending'
 AND ((r.payload->>'student_id')::bigint=$2 OR NOT EXISTS (SELECT 1 FROM team_memberships m WHERE m.team_id=t.id))`, cid, sid)
	return err
}

// Serialize changes with other teams, course settings and withdrawals in this course.
func (s *Store) ApplyTeamChange(ctx context.Context, cid, actor int64, m course.TeamChange) (course.Team, error) {
	var result course.Team
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	c, err := lockedCourse(ctx, tx, cid)
	if err != nil {
		return result, err
	}
	teams, err := readTeams(ctx, tx, cid)
	if err != nil {
		return result, err
	}
	enrolled := map[int64]bool{}
	for _, sid := range []int64{actor, m.StudentID, m.ReplacementID} {
		if sid == 0 {
			continue
		}
		var found bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM course_enrollments WHERE course_id=$1 AND student_id=$2)`, cid, sid).Scan(&found)
		if err != nil {
			return result, err
		}
		enrolled[sid] = found
	}
	next, err := m.Transition(c, teams, actor, enrolled, time.Now())
	if err != nil {
		return result, err
	}
	var old course.Team
	for _, t := range teams {
		if t.ID == next.ID {
			old = t
			break
		}
	}
	if next.Status == course.Disbanded {
		if err := checkTeamRelease(ctx, tx, cid, next.ID); err != nil {
			return result, err
		}
	}
	if next.ID == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO teams(course_id,name,status) VALUES($1,$2,$3) RETURNING id,created_at`, cid, next.Name, next.Status).Scan(&next.ID, &next.CreatedAt)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE teams SET name=$2,status=$3,finalized_at=$4,disbanded_at=$5,
   min_team_size=$6,max_team_size=$7 WHERE id=$1`,
			next.ID, next.Name, next.Status, next.FinalizedAt, next.DisbandedAt, next.MinTeamSize, next.MaxTeamSize)
	}
	if err != nil {
		return result, mapPgError(err)
	}
	if err = persistTeam(ctx, tx, old, next, actor, m.Action); err != nil {
		return result, err
	}
	return next, tx.Commit()
}

func lockedCourse(ctx context.Context, tx *sql.Tx, id int64) (course.Course, error) {
	c, err := scanCourse(tx.QueryRowContext(ctx, `SELECT `+courseColumns+` FROM courses WHERE id=$1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, course.ErrNotFound
	}
	return c, err
}

// Keep existing membership rows and their timestamps when other members change.
func persistTeam(ctx context.Context, tx *sql.Tx, old, next course.Team, actor int64, action string) error {
	for _, id := range old.Invitations {
		if slices.Contains(next.Invitations, id) {
			continue
		}
		status := "cancelled"
		if id == actor && action == "accept" {
			status = "accepted"
		}
		if id == actor && action == "decline" {
			status = "declined"
		}
		_, err := tx.ExecContext(ctx, `UPDATE team_change_requests SET status=$3,reviewed_at=now() WHERE team_id=$1 AND request_type='invite' AND status='pending' AND (payload->>'student_id')::bigint=$2`, next.ID, id, status)
		if err != nil {
			return err
		}
	}
	for _, id := range next.Invitations {
		if slices.Contains(old.Invitations, id) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO team_change_requests(team_id,requested_by_id,request_type,payload) VALUES ($1,$2,'invite',jsonb_build_object('student_id',$3::bigint))`, next.ID, actor, id); err != nil {
			return err
		}
	}
	for _, id := range old.Members {
		if slices.Contains(next.Members, id) {
			continue
		}
		if err := reclaimStudent(ctx, tx, next.CourseID, id, next.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM team_memberships WHERE team_id=$1 AND student_id=$2", next.ID, id); err != nil {
			return err
		}
	}
	for _, id := range next.Members {
		if !slices.Contains(old.Members, id) {
			if _, err := tx.ExecContext(ctx, "INSERT INTO team_memberships(team_id,student_id) VALUES($1,$2)", next.ID, id); err != nil {
				return err
			}
			// The chosen invitation was resolved above. Only a student's
			// acceptance counts as declining competing offers.
			status := "cancelled"
			if action == "accept" && id == actor {
				status = "declined"
			}
			_, err := tx.ExecContext(ctx, `UPDATE team_change_requests r
				SET status=$3, reviewed_at=now()
				FROM teams t
				WHERE t.id=r.team_id AND t.course_id=$1
				  AND r.request_type='invite' AND r.status='pending'
				  AND (r.payload->>'student_id')::bigint=$2`, next.CourseID, id, status)
			if err != nil {
				return err
			}
		}
		if old.IsReady(id) != next.IsReady(id) {
			if _, err := tx.ExecContext(ctx, `UPDATE team_memberships SET ready_at=CASE WHEN $3 THEN now() END WHERE team_id=$1 AND student_id=$2`, next.ID, id, next.IsReady(id)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Lock the same course as disbandment and instructor membership changes.
func (s *Store) AcquireGrant(ctx context.Context, cid, sid, tid int64, r resource.Resource, build store.BuildGrantSpec) (resource.Resource, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return resource.Resource{}, err
	}
	defer tx.Rollback()
	c, err := lockedCourse(ctx, tx, cid)
	if err != nil {
		return resource.Resource{}, err
	}
	set := resource.ResourceSet{CourseID: cid, ID: r.ResourceSetID}
	err = tx.QueryRowContext(ctx,
		`SELECT resource_class_id,spec,owner_type,expires_at,deleting,`+setBindings+
			` FROM resource_sets WHERE course_id=$1 AND id=$2 FOR SHARE`,
		cid, r.ResourceSetID,
	).Scan(
		&set.ResourceClassID, &set.Spec, &set.OwnerType, &set.ExpiresAt,
		&set.Deleting, bindings{&set.Dependencies},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.Resource{}, course.ErrForbidden
	}
	if err != nil {
		return resource.Resource{}, err
	}
	if !set.OwnerType.Supported() {
		return resource.Resource{}, course.ErrForbidden
	}
	student := resource.StudentInfo{ID: sid}
	err = tx.QueryRowContext(ctx, `SELECT s.username FROM students s JOIN course_enrollments e ON s.id=e.student_id WHERE e.course_id=$1 AND s.id=$2`, cid, sid).Scan(&student.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.Resource{}, course.ErrForbidden
	}
	if err != nil {
		return resource.Resource{}, err
	}
	var t course.Team
	if set.OwnerType != resource.OwnerTypeStudent {
		t.ID = tid
		err = tx.QueryRowContext(ctx, `SELECT t.status,t.name FROM teams t JOIN team_memberships m ON m.team_id=t.id
 WHERE t.course_id=$1 AND t.id=$2 AND m.student_id=$3`, cid, t.ID, sid).Scan(&t.Status, &t.Name)
		if errors.Is(err, sql.ErrNoRows) {
			return resource.Resource{}, course.ErrForbidden
		}
		if err != nil {
			return resource.Resource{}, err
		}
		if t.Status != course.Finalized {
			return resource.Resource{}, course.ErrFinalizedOnly
		}
	}
	r.OwnerID, r.TeamID = set.OwnerType.Scope(sid, t.ID)
	var used int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM resources WHERE resource_set_id=$1 AND owner_id=$2 AND COALESCE(team_id,0)=$3`, set.ID, r.OwnerID, r.TeamID).Scan(&used)
	if err != nil {
		return resource.Resource{}, err
	}
	if !c.Active {
		return resource.Resource{}, resource.ErrCourseInactive
	}
	if set.ExpiredAt(time.Now()) {
		return resource.Resource{}, resource.ErrExpired
	}
	if set.Deleting {
		return resource.Resource{}, resource.ErrSetDeleting
	}
	limit, err := set.OwnerLimit()
	if err != nil {
		return resource.Resource{}, err
	}
	if used >= limit {
		return resource.Resource{}, resource.ErrLimit
	}
	if err = tx.QueryRowContext(ctx, "SELECT nextval(pg_get_serial_sequence('resources','id'))").Scan(&r.ID); err != nil {
		return resource.Resource{}, err
	}
	deps, err := bindGrants(ctx, tx, set, &r, sid, t.ID)
	if err != nil {
		return resource.Resource{}, err
	}
	if build != nil {
		info := resource.TeamInfo{ID: t.ID, Name: t.Name}
		rows, err := tx.QueryContext(ctx, `SELECT s.id,s.username FROM team_memberships m
 JOIN students s ON s.id=m.student_id WHERE m.team_id=$1 ORDER BY s.id`, t.ID)
		if err != nil {
			return resource.Resource{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var member resource.StudentInfo
			if err := rows.Scan(&member.ID, &member.Username); err != nil {
				return resource.Resource{}, err
			}
			info.Members = append(info.Members, member)
		}
		if err := rows.Err(); err != nil {
			return resource.Resource{}, err
		}
		taken, err := reservedNames(ctx, tx, set.ResourceClassID)
		if err != nil {
			return resource.Resource{}, err
		}
		r.Spec, err = build(r.ID, c, info, student, deps, taken)
		if err != nil {
			return resource.Resource{}, err
		}
	}
	if set.ExpiredAt(time.Now()) {
		return resource.Resource{}, resource.ErrExpired
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO resources(id,resource_set_id,resource_class_id,owner_id,spec,phase,next_attempt,team_id)
 SELECT $5,id,resource_class_id,$3,coalesce($4::jsonb,'{}'),COALESCE(NULLIF($6,''),'active'),$7,NULLIF($8::bigint,0) FROM resource_sets WHERE course_id=$1 AND id=$2
 RETURNING id,resource_class_id,spec,status,created_at,last_updated`, cid, r.ResourceSetID, r.OwnerID, r.Spec, r.ID, r.Phase, r.NextAttempt, r.TeamID).Scan(&r.ID, &r.ResourceClassID, &r.Spec, &r.Status, &r.CreatedAt, &r.LastUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return resource.Resource{}, course.ErrForbidden
	}
	if err != nil {
		return resource.Resource{}, err
	}
	for name, id := range r.Dependencies {
		if _, err = tx.ExecContext(ctx, "INSERT INTO grant_dependencies(grant_id,name,prerequisite_id) VALUES($1,$2,$3)", r.ID, name, id); err != nil {
			return resource.Resource{}, err
		}
	}
	return r, tx.Commit()
}

func checkTeamRelease(ctx context.Context, tx *sql.Tx, cid, tid int64) error {
	var owned bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM resources r JOIN resource_sets rs ON rs.id=r.resource_set_id WHERE rs.course_id=$1 AND ($2::bigint=0 OR (rs.owner_type='Team' AND r.owner_id=$2) OR r.team_id=$2))`, cid, tid).Scan(&owned)
	if err != nil {
		return err
	}
	if owned {
		return course.ErrTeamResources
	}
	return nil
}

// Different courses and provisioner records can target the same cluster.
// Lock before taking the snapshot so concurrent grants see committed names.
func reservedNames(ctx context.Context, tx *sql.Tx, classID int64) (map[string]bool, error) {
	if _, err := tx.ExecContext(ctx,
		`SELECT id FROM resource_classes WHERE id=$1 FOR NO KEY UPDATE`,
		classID,
	); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT spec->>'name' FROM resources`+
			` WHERE resource_class_id=$1 AND jsonb_typeof(spec->'name')='string'`,
		classID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = true
	}
	return names, rows.Err()
}
