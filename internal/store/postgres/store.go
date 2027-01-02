package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

// Store persists data inside Postgres.
type Store struct {
	db        *sql.DB
	resources *ResourceStore
}

// New creates a Store backed by the provided database handle.
func New(db *sql.DB) *Store {
	if db == nil {
		panic("postgres store requires a db handle")
	}
	return &Store{db: db, resources: NewResourceStore(db)}
}

var _ store.Store = (*Store)(nil)

const courseColumns = `id, code, title, term, active, created_at, updated_at,
 add_drop_deadline, max_team_size, team_lock_date, min_team_size, team_formation_policy,
 enrollment_password <> ''`

func (s *Store) ListCourses(ctx context.Context) ([]course.Course, error) {
	return s.queryCourses(ctx, "ORDER BY id")
}

// queryCourses loads instructor assignments consistently for catalog and membership queries.
func (s *Store) queryCourses(ctx context.Context, clause string, args ...any) ([]course.Course, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+courseColumns+" FROM courses "+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	courses := make([]course.Course, 0)
	ids := make([]int64, 0)
	for rows.Next() {
		c, err := scanCourse(rows)
		if err != nil {
			return nil, err
		}
		courses = append(courses, c)
		ids = append(ids, c.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(courses) == 0 {
		return courses, nil
	}

	instructors, err := s.fetchInstructors(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range courses {
		courses[i].Instructors = cloneInstructors(instructors[courses[i].ID])
	}
	return courses, nil
}

func (s *Store) GetCourse(ctx context.Context, id int64) (course.Course, error) {
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT %s FROM courses WHERE id = $1`, courseColumns), id)
	c, err := scanCourse(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return course.Course{}, course.ErrNotFound
		}
		return course.Course{}, err
	}
	instructors, err := s.fetchInstructors(ctx, []int64{id})
	if err != nil {
		return course.Course{}, err
	}
	c.Instructors = cloneInstructors(instructors[id])
	return c, nil
}

func (s *Store) CreateCourse(ctx context.Context, input course.CreateCourseInput) (course.Course, error) {
	return s.ImportCourse(ctx, input, true, nil)
}

func (s *Store) ImportCourse(ctx context.Context, input course.CreateCourseInput, active bool, sets []resource.ResourceSet) (course.Course, error) {
	if err := course.ValidateCreate(input); err != nil {
		return course.Course{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return course.Course{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var createdID int64
	err = tx.QueryRowContext(ctx, `
        INSERT INTO courses (code, title, term, add_drop_deadline, max_team_size,
                             team_lock_date, min_team_size, team_formation_policy, active, enrollment_password)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		input.Code, input.Title, input.Term, input.AddDropDeadline, input.TeamSize(),
		input.TeamLockDate, input.Minimum(), input.Policy(), active, input.EnrollmentPassword,
	).Scan(&createdID)
	if err != nil {
		return course.Course{}, mapPgError(err)
	}

	if len(input.Instructors) > 0 {
		if err := insertInstructors(ctx, tx, createdID, input.Instructors); err != nil {
			return course.Course{}, mapPgError(err)
		}
	}

	if err = store.InsertSets(createdID, sets, func(rs resource.ResourceSet) (resource.ResourceSet, error) {
		return insertSet(ctx, tx, rs)
	}); err != nil {
		return course.Course{}, err
	}
	if err := tx.Commit(); err != nil {
		return course.Course{}, err
	}
	return s.GetCourse(ctx, createdID)
}

func (s *Store) UpdateCourse(ctx context.Context, id int64, input course.UpdateCourseInput) (course.Course, error) {
	if err := course.ValidateUpdate(input); err != nil {
		return course.Course{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return course.Course{}, err
	}
	defer func() { _ = tx.Rollback() }()

	assignments := make([]string, 0, 3)
	args := make([]any, 0, 3)
	idx := 1
	if input.Code != nil {
		assignments = append(assignments, fmt.Sprintf("code = $%d", idx))
		args = append(args, *input.Code)
		idx++
	}
	if input.Title != nil {
		assignments = append(assignments, fmt.Sprintf("title = $%d", idx))
		args = append(args, *input.Title)
		idx++
	}
	if input.Term != nil {
		assignments = append(assignments, fmt.Sprintf("term = $%d", idx))
		args = append(args, *input.Term)
		idx++
	}
	if input.Active != nil {
		assignments = append(assignments, fmt.Sprintf("active = $%d", idx))
		args = append(args, *input.Active)
		idx++
	}
	if input.AddDropDeadline != nil {
		assignments = append(assignments, fmt.Sprintf("add_drop_deadline = $%d", idx))
		args = append(args, input.AddDropDeadline)
		idx++
	}
	if input.MaxTeamSize != nil || input.MinTeamSize != nil || input.TeamPolicy != "" {
		current, err := lockedCourse(ctx, tx, id)
		if err != nil {
			return course.Course{}, err
		}
		teams, err := readTeams(ctx, tx, id)
		if err != nil {
			return course.Course{}, err
		}
		next, err := current.WithTeamSettings(input, teams)
		if err != nil {
			return course.Course{}, err
		}
		policyChanged := next.TeamPolicy != current.TeamPolicy
		if policyChanged || next.MinTeamSize != current.MinTeamSize {
			if _, err = tx.ExecContext(ctx, `UPDATE teams SET status='forming'
    WHERE course_id=$1 AND status='pending' AND ($2 OR min_team_size IS NULL)`, id, policyChanged); err != nil {
				return course.Course{}, err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE team_memberships m SET ready_at=NULL
    FROM teams t WHERE t.id=m.team_id AND t.course_id=$1 AND t.status='forming'
    AND ($2 OR t.min_team_size IS NULL)`, id, policyChanged); err != nil {
				return course.Course{}, err
			}
			if next.TeamPolicy == course.InstructorPolicy {
				if _, err = tx.ExecContext(ctx, `UPDATE team_change_requests r SET status='cancelled',reviewed_at=now() FROM teams t WHERE t.id=r.team_id AND t.course_id=$1 AND r.request_type='invite' AND r.status='pending'`, id); err != nil {
					return course.Course{}, err
				}
			}
		}
		assignments = append(assignments, fmt.Sprintf("min_team_size=$%d,max_team_size=$%d,team_formation_policy=$%d", idx, idx+1, idx+2))
		args = append(args, next.MinTeamSize, next.MaxTeamSize, next.TeamPolicy)
		idx += 3
	}
	if input.TeamLockDate != nil || input.ClearTeamLock {
		assignments = append(assignments, fmt.Sprintf("team_lock_date = $%d", idx))
		args = append(args, input.TeamLockDate)
		idx++
	}
	rowConfirmed := false
	if len(assignments) > 0 {
		assignments = append(assignments, "updated_at = NOW()")
		args = append(args, id)
		query := fmt.Sprintf("UPDATE courses SET %s WHERE id = $%d", strings.Join(assignments, ", "), idx)
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return course.Course{}, mapPgError(err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return course.Course{}, err
		}
		if affected == 0 {
			return course.Course{}, course.ErrNotFound
		}
		rowConfirmed = true
	}
	if input.Instructors != nil {
		if !rowConfirmed {
			if err := ensureCourseExists(ctx, tx, id); err != nil {
				return course.Course{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM course_instructors WHERE course_id = $1`, id); err != nil {
			return course.Course{}, err
		}
		if len(*input.Instructors) > 0 {
			if err := insertInstructors(ctx, tx, id, *input.Instructors); err != nil {
				return course.Course{}, mapPgError(err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return course.Course{}, err
	}

	return s.GetCourse(ctx, id)
}

func (s *Store) UpdateCourseActive(ctx context.Context, id int64, active bool) (course.Course, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE courses SET active = $1, updated_at = NOW() WHERE id = $2`, active, id)
	if err != nil {
		return course.Course{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return course.Course{}, err
	}
	if n == 0 {
		return course.Course{}, course.ErrNotFound
	}
	return s.GetCourse(ctx, id)
}

func (s *Store) DeleteCourse(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockedCourse(ctx, tx, id); err != nil {
		return err
	}
	if err = checkTeamRelease(ctx, tx, id, 0); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM courses WHERE id=$1", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FindProfessorIDBySubject(ctx context.Context, subject string) (int64, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return 0, course.ErrNotFound
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM professors WHERE keycloak_id = $1`, subject).Scan(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, course.ErrNotFound
		}
		return 0, err
	}
	return id, nil
}

func (s *Store) ListProfessors(ctx context.Context) ([]course.Professor, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, keycloak_id, username, COALESCE(NULLIF('', ''), username) AS email, created_at FROM professors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var profs []course.Professor
	for rows.Next() {
		var p course.Professor
		if err := rows.Scan(&p.ID, &p.KeycloakID, &p.Name, &p.Email, &p.CreatedAt); err != nil {
			return nil, err
		}
		profs = append(profs, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return profs, nil
}

func (s *Store) ProfessorCourses(ctx context.Context, professorID int64) ([]course.Course, error) {
	return s.queryCourses(ctx, `WHERE id IN (SELECT course_id FROM course_instructors WHERE professor_id=$1) ORDER BY id`, professorID)
}

func (s *Store) ListStudents(ctx context.Context) ([]course.Student, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, keycloak_id, COALESCE(university_id, ''), username, created_at FROM students ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var students []course.Student
	for rows.Next() {
		var st course.Student
		if err := rows.Scan(&st.ID, &st.KeycloakID, &st.UniversityID, &st.FullName, &st.CreatedAt); err != nil {
			return nil, err
		}
		students = append(students, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return students, nil
}

func (s *Store) StudentCourses(ctx context.Context, studentID int64) ([]course.Course, error) {
	return s.queryCourses(ctx, `WHERE id IN (SELECT course_id FROM course_enrollments WHERE student_id=$1) ORDER BY id`, studentID)
}

func (s *Store) EnrollStudent(ctx context.Context, courseID int64, studentID int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO course_enrollments (course_id, student_id) VALUES ($1, $2)`, courseID, studentID)
	if err != nil {
		return mapPgError(err)
	}
	return nil
}

func (s *Store) UnenrollStudent(ctx context.Context, courseID int64, studentID int64) error {
	return s.setEnrollment(ctx, courseID, studentID, false, false, "")
}

// Resource store delegation

func (s *Store) CreateResourceClass(ctx context.Context, rc resource.ResourceClass) (resource.ResourceClass, error) {
	return s.resources.CreateResourceClass(ctx, rc)
}

func (s *Store) GetResourceClass(ctx context.Context, id int64) (resource.ResourceClass, error) {
	return s.resources.GetResourceClass(ctx, id)
}

func (s *Store) ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error) {
	return s.resources.ListResourceClasses(ctx)
}

func (s *Store) UpdateResourceClass(ctx context.Context, rc resource.ResourceClass) error {
	return s.resources.UpdateResourceClass(ctx, rc)
}

func (s *Store) DeleteResourceClass(ctx context.Context, id int64) error {
	return s.resources.DeleteResourceClass(ctx, id)
}

func (s *Store) CreateResourceSet(ctx context.Context, rs resource.ResourceSet) (resource.ResourceSet, error) {
	return s.resources.CreateResourceSet(ctx, rs)
}

func (s *Store) GetResourceSet(ctx context.Context, id int64) (resource.ResourceSet, error) {
	return s.resources.GetResourceSet(ctx, id)
}

func (s *Store) ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error) {
	return s.resources.ListResourceSetsByCourse(ctx, courseID)
}

func (s *Store) ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error) {
	return s.resources.ListResourceSetsByClass(ctx, resourceClassID)
}

func (s *Store) UpdateResourceSet(ctx context.Context, rs resource.ResourceSet) error {
	return s.resources.UpdateResourceSet(ctx, rs)
}

func (s *Store) RenameResourceSet(ctx context.Context, cid, id int64, name string) error {
	return s.resources.RenameResourceSet(ctx, cid, id, name)
}

func (s *Store) RemoveResourceSet(ctx context.Context, courseID, id int64, opts resource.Removal) error {
	return s.resources.RemoveResourceSet(ctx, courseID, id, opts)
}

func (s *Store) CreateResource(ctx context.Context, r resource.Resource) (resource.Resource, error) {
	return s.resources.CreateResource(ctx, r)
}

func (s *Store) GetResource(ctx context.Context, id int64) (resource.Resource, error) {
	return s.resources.GetResource(ctx, id)
}

func (s *Store) ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error) {
	return s.resources.ListResourcesBySet(ctx, resourceSetID)
}

func (s *Store) UpdateResource(ctx context.Context, r resource.Resource) error {
	return s.resources.UpdateResource(ctx, r)
}

func (s *Store) DeleteResource(ctx context.Context, id int64) error {
	return s.resources.DeleteResource(ctx, id)
}

func (s *Store) fetchInstructors(ctx context.Context, courseIDs []int64) (map[int64][]course.Instructor, error) {
	result := make(map[int64][]course.Instructor, len(courseIDs))
	if len(courseIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(courseIDs))
	args := make([]any, len(courseIDs))
	for i, id := range courseIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	query := fmt.Sprintf(`SELECT course_id, professor_id, role FROM course_instructors WHERE course_id IN (%s) ORDER BY course_id, professor_id`, strings.Join(placeholders, ","))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var courseID int64
		var inst course.Instructor
		if err := rows.Scan(&courseID, &inst.ProfessorID, &inst.Role); err != nil {
			return nil, err
		}
		result[courseID] = append(result[courseID], inst)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func insertInstructors(ctx context.Context, tx *sql.Tx, courseID int64, instructors []course.Instructor) error {
	for _, inst := range instructors {
		role := normalizeRole(inst.Role)
		if _, err := tx.ExecContext(ctx, `INSERT INTO course_instructors (course_id, professor_id, role) VALUES ($1, $2, $3)`, courseID, inst.ProfessorID, role); err != nil {
			return err
		}
	}
	return nil
}

func scanCourse(scanner interface{ Scan(dest ...any) error }) (course.Course, error) {
	var c course.Course
	if err := scanner.Scan(
		&c.ID, &c.Code, &c.Title, &c.Term, &c.Active, &c.CreatedAt, &c.UpdatedAt,
		&c.AddDropDeadline, &c.MaxTeamSize, &c.TeamLockDate, &c.MinTeamSize, &c.TeamPolicy, &c.PasswordRequired,
	); err != nil {
		return course.Course{}, err
	}
	return c, nil
}

func cloneInstructors(in []course.Instructor) []course.Instructor {
	if len(in) == 0 {
		return nil
	}
	out := make([]course.Instructor, len(in))
	copy(out, in)
	return out
}

func normalizeRole(role string) string {
	trimmed := strings.TrimSpace(role)
	if trimmed == "" {
		return "primary"
	}
	return trimmed
}

func ensureCourseExists(ctx context.Context, tx *sql.Tx, id int64) error {
	var existsID int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM courses WHERE id = $1`, id).Scan(&existsID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return course.ErrNotFound
		}
		return err
	}
	return nil
}

func mapPgError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "23505":
		if pgErr.ConstraintName == "courses_code_key" {
			return course.ErrDuplicateCode
		}
		return errors.New("record already exists")
	case "23514":
		return errors.New("invalid course dates or values, check the team lock date")
	case "22001":
		return errors.New("field exceeds allowed length")
	case "23503":
		return errors.New("related record missing")
	default:
		return err
	}
}

func (s *Store) GetTeam(ctx context.Context, id int64) (course.Team, error) {
	var t course.Team
	err := s.db.QueryRowContext(ctx, `SELECT id, course_id, name, status, created_at, min_team_size, max_team_size
 FROM teams WHERE id = $1`, id).
		Scan(&t.ID, &t.CourseID, &t.Name, &t.Status, &t.CreatedAt, &t.MinTeamSize, &t.MaxTeamSize)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return course.Team{}, course.ErrNotFound
		}
		return course.Team{}, err
	}
	return t, nil
}

func (s *Store) FindStudentIDBySubject(ctx context.Context, subject string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM students WHERE keycloak_id=$1`, subject).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, course.ErrNotFound
	}
	return id, err
}

func (s *Store) StudentTeamIDs(ctx context.Context, courseID, studentID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id FROM teams t JOIN team_memberships m ON m.team_id=t.id WHERE t.course_id=$1 AND t.status<>'disbanded' AND m.student_id=$2`, courseID, studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Skip inserts on repeat requests, including sequence increments. The unique
// subject constraint handles two first requests racing to create one profile.
func (s *Store) EnsureProfessor(ctx context.Context, subject, username string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO professors (keycloak_id,username)
 SELECT $1::uuid,$2 WHERE NOT EXISTS (SELECT FROM professors WHERE keycloak_id=$1)
 ON CONFLICT (keycloak_id) DO NOTHING`, subject, username)
	return err
}
func (s *Store) EnsureStudent(ctx context.Context, subject, username string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO students (keycloak_id,username)
 SELECT $1::uuid,$2 WHERE NOT EXISTS (SELECT FROM students WHERE keycloak_id=$1)
 ON CONFLICT (keycloak_id) DO NOTHING`, subject, username)
	return err
}

func (s *Store) CourseRoster(ctx context.Context, courseID int64) ([]course.RosterEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT s.id,s.username,COALESCE(s.university_id,'')
 FROM students s JOIN course_enrollments e ON e.student_id=s.id
 WHERE e.course_id=$1 ORDER BY s.id`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roster := make([]course.RosterEntry, 0)
	for rows.Next() {
		var entry course.RosterEntry
		if err := rows.Scan(&entry.StudentID, &entry.Username, &entry.UniversityID); err != nil {
			return nil, err
		}
		roster = append(roster, entry)
	}
	return roster, rows.Err()
}

func (s *Store) EnrollmentPassword(ctx context.Context, id int64) (string, error) {
	var password string
	err := s.db.QueryRowContext(ctx, `SELECT enrollment_password FROM courses WHERE id=$1`, id).Scan(&password)
	if errors.Is(err, sql.ErrNoRows) {
		return "", course.ErrNotFound
	}
	return password, err
}

func (s *Store) SetEnrollmentPassword(ctx context.Context, id int64, password string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE courses SET enrollment_password=$1, updated_at=now() WHERE id=$2`, password, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return course.ErrNotFound
	}
	return err
}

// Hold the course lock across enrollment checks and the membership change.
func (s *Store) SetSelfEnrollment(ctx context.Context, courseID, studentID int64, enrolled bool, password string) error {
	return s.setEnrollment(ctx, courseID, studentID, enrolled, true, password)
}

func (s *Store) setEnrollment(ctx context.Context, courseID, studentID int64, enrolled, self bool, password string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := scanCourse(tx.QueryRowContext(ctx, `SELECT `+courseColumns+` FROM courses WHERE id=$1 FOR UPDATE`, courseID))
	if errors.Is(err, sql.ErrNoRows) {
		return course.ErrNotFound
	}
	if err != nil {
		return err
	}
	if self && !c.EnrollmentOpen(time.Now()) {
		return course.ErrEnrollmentClosed
	}
	if self && enrolled && c.PasswordRequired {
		var current string
		err = tx.QueryRowContext(ctx, `SELECT enrollment_password FROM courses WHERE id=$1`, courseID).Scan(&current)
		if err != nil {
			return err
		}
		if err = course.CheckEnrollmentPassword(current, password); err != nil {
			return err
		}
	}
	query := `DELETE FROM course_enrollments WHERE course_id=$1 AND student_id=$2`
	if enrolled {
		query = `INSERT INTO course_enrollments(course_id,student_id) VALUES($1,$2) ON CONFLICT (course_id,student_id) DO NOTHING`
	}
	res, err := tx.ExecContext(ctx, query, courseID, studentID)
	if err != nil {
		return mapPgError(err)
	}
	if !enrolled {
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if !self && n == 0 {
			return course.ErrNotFound
		}
		teams, err := readTeams(ctx, tx, courseID)
		if err != nil {
			return err
		}
		for _, team := range teams {
			if team.Status == course.Disbanded || !slices.Contains(team.Members, studentID) {
				continue
			}
			if err := team.CanWithdraw(c, self); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE team_memberships SET ready_at=NULL WHERE team_id=$1", team.ID); err != nil {
				return err
			}
			if team.Status == course.Pending {
				if _, err = tx.ExecContext(ctx, "UPDATE teams SET status='forming' WHERE id=$1", team.ID); err != nil {
					return err
				}
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM team_memberships WHERE team_id=$1 AND student_id=$2", team.ID, studentID); err != nil {
				return err
			}
		}
		if err = reclaimStudent(ctx, tx, courseID, studentID, 0); err != nil {
			return err
		}
		if err = cancelInvites(ctx, tx, courseID, studentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
