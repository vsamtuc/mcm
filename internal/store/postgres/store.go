package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

const courseColumns = `id, code, title, term, active, created_at, updated_at, add_drop_deadline`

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
	if err := course.ValidateCreate(input); err != nil {
		return course.Course{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return course.Course{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var createdID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO courses (code,title,term,add_drop_deadline)
 VALUES ($1,$2,$3,$4) RETURNING id`, input.Code, input.Title, input.Term, input.AddDropDeadline).Scan(&createdID)
	if err != nil {
		return course.Course{}, mapPgError(err)
	}

	if len(input.Instructors) > 0 {
		if err := insertInstructors(ctx, tx, createdID, input.Instructors); err != nil {
			return course.Course{}, mapPgError(err)
		}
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
	res, err := s.db.ExecContext(ctx, `DELETE FROM courses WHERE id = $1`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return course.ErrNotFound
	}
	return nil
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
	res, err := s.db.ExecContext(ctx, `DELETE FROM course_enrollments WHERE course_id = $1 AND student_id = $2`, courseID, studentID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return course.ErrNotFound
	}
	return nil
}

func (s *Store) ListTeams(ctx context.Context, courseID int64) ([]course.Team, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, course_id, name, status, created_at FROM teams WHERE course_id = $1 ORDER BY id`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var teams []course.Team
	for rows.Next() {
		var t course.Team
		if err := rows.Scan(&t.ID, &t.CourseID, &t.Name, &t.Status, &t.CreatedAt); err != nil {
			return nil, err
		}
		teams = append(teams, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return teams, nil
}

func (s *Store) CreateTeam(ctx context.Context, input course.CreateTeamInput) (course.Team, error) {
	if strings.TrimSpace(input.Name) == "" {
		return course.Team{}, fmt.Errorf("team name cannot be empty")
	}
	var t course.Team
	err := s.db.QueryRowContext(ctx, `INSERT INTO teams (course_id, name, status) VALUES ($1, $2, COALESCE(NULLIF($3, ''), 'pending')) RETURNING id, course_id, name, status, created_at`, input.CourseID, input.Name, input.Status).
		Scan(&t.ID, &t.CourseID, &t.Name, &t.Status, &t.CreatedAt)
	if err != nil {
		return course.Team{}, mapPgError(err)
	}
	return t, nil
}

func (s *Store) UpdateTeam(ctx context.Context, teamID int64, input course.UpdateTeamInput) (course.Team, error) {
	assignments := make([]string, 0, 2)
	args := make([]any, 0, 2)
	idx := 1
	if input.Name != nil {
		assignments = append(assignments, fmt.Sprintf("name = $%d", idx))
		args = append(args, *input.Name)
		idx++
	}
	if input.Status != nil {
		assignments = append(assignments, fmt.Sprintf("status = $%d", idx))
		args = append(args, *input.Status)
		idx++
	}
	if len(assignments) == 0 {
		// nothing to change, just fetch existing
		return s.GetTeam(ctx, teamID)
	}
	args = append(args, teamID)
	query := fmt.Sprintf("UPDATE teams SET %s WHERE id = $%d", strings.Join(assignments, ", "), idx)
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return course.Team{}, mapPgError(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return course.Team{}, err
	}
	if n == 0 {
		return course.Team{}, course.ErrNotFound
	}
	return s.GetTeam(ctx, teamID)
}

func (s *Store) DeleteTeam(ctx context.Context, teamID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM teams WHERE id = $1`, teamID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return course.ErrNotFound
	}
	return nil
}

func (s *Store) AddTeamMember(ctx context.Context, teamID int64, studentID int64) (course.Team, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO team_memberships (team_id, student_id) VALUES ($1, $2)`, teamID, studentID); err != nil {
		return course.Team{}, mapPgError(err)
	}
	return s.GetTeam(ctx, teamID)
}

func (s *Store) RemoveTeamMember(ctx context.Context, teamID int64, studentID int64) (course.Team, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM team_memberships WHERE team_id = $1 AND student_id = $2`, teamID, studentID)
	if err != nil {
		return course.Team{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return course.Team{}, err
	}
	if n == 0 {
		return course.Team{}, course.ErrNotFound
	}
	return s.GetTeam(ctx, teamID)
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

func (s *Store) DeleteResourceSet(ctx context.Context, id int64) error {
	return s.resources.DeleteResourceSet(ctx, id)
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
	if err := scanner.Scan(&c.ID, &c.Code, &c.Title, &c.Term, &c.Active, &c.CreatedAt, &c.UpdatedAt, &c.AddDropDeadline); err != nil {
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
	err := s.db.QueryRowContext(ctx, `SELECT id, course_id, name, status, created_at FROM teams WHERE id = $1`, id).
		Scan(&t.ID, &t.CourseID, &t.Name, &t.Status, &t.CreatedAt)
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
	rows, err := s.db.QueryContext(ctx, `SELECT t.id FROM teams t JOIN team_memberships m ON m.team_id=t.id WHERE t.course_id=$1 AND m.student_id=$2`, courseID, studentID)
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

// Hold the course lock across the window check and membership change so that
// concurrent course edits cannot close enrollment between the two operations.
func (s *Store) SetSelfEnrollment(ctx context.Context, courseID, studentID int64, enrolled bool) error {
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
	if !c.EnrollmentOpen(time.Now()) {
		return course.ErrEnrollmentClosed
	}
	query := `DELETE FROM course_enrollments WHERE course_id=$1 AND student_id=$2`
	if enrolled {
		query = `INSERT INTO course_enrollments(course_id,student_id) VALUES($1,$2) ON CONFLICT (course_id,student_id) DO NOTHING`
	}
	if _, err := tx.ExecContext(ctx, query, courseID, studentID); err != nil {
		return mapPgError(err)
	}
	return tx.Commit()
}
