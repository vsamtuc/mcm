package memory

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

// Store is an in-memory implementation of store.Store for local development.
type Store struct {
	passwords         map[int64]string
	busy              sync.Map
	mu                sync.RWMutex
	nextCourseID      int64
	nextProfessorID   int64
	nextStudentID     int64
	nextTeamID        int64
	courses           map[int64]course.Course
	professorSubjects map[string]int64
	professors        map[int64]course.Professor
	students          map[int64]course.Student
	enrollments       map[int64]map[int64]struct{}
	teams             map[int64]course.Team
	resources         *ResourceStore
}

// New creates an empty memory store instance.
func New() *Store {
	return &Store{
		passwords:         make(map[int64]string),
		nextCourseID:      1,
		nextProfessorID:   1,
		nextStudentID:     1,
		nextTeamID:        1,
		courses:           make(map[int64]course.Course),
		professorSubjects: make(map[string]int64),
		professors:        make(map[int64]course.Professor),
		students:          make(map[int64]course.Student),
		enrollments:       make(map[int64]map[int64]struct{}),
		teams:             make(map[int64]course.Team),
		resources:         NewResourceStore(),
	}
}

func (s *Store) ListCourses(ctx context.Context) ([]course.Course, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]course.Course, 0, len(s.courses))
	for _, c := range s.courses {
		items = append(items, c)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

func (s *Store) GetCourse(ctx context.Context, id int64) (course.Course, error) {
	if err := ctx.Err(); err != nil {
		return course.Course{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.courses[id]
	if !ok {
		return course.Course{}, course.ErrNotFound
	}
	return c, nil
}

func (s *Store) CreateCourse(ctx context.Context, input course.CreateCourseInput) (course.Course, error) {
	return s.ImportCourse(ctx, input, true, nil)
}

func (s *Store) ImportCourse(ctx context.Context, input course.CreateCourseInput, active bool, sets []resource.ResourceSet) (course.Course, error) {
	if err := course.ValidateCreate(input); err != nil {
		return course.Course{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.courses {
		if c.Code == input.Code {
			return course.Course{}, course.ErrDuplicateCode
		}
	}
	id := s.nextCourseID
	s.nextCourseID++
	now := time.Now()
	c := course.Course{
		ID:               id,
		Code:             input.Code,
		Title:            input.Title,
		Term:             input.Term,
		PasswordRequired: input.EnrollmentPassword != "",
		Active:           active, AddDropDeadline: input.AddDropDeadline,
		MinTeamSize: input.Minimum(), TeamPolicy: input.Policy(), MaxTeamSize: input.TeamSize(), TeamLockDate: input.TeamLockDate,
		Instructors: append([]course.Instructor(nil), input.Instructors...),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	r := s.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	first := r.nextSetID
	if err := store.InsertSets(id, sets, r.insertSet); err != nil {
		for i := first; i < r.nextSetID; i++ {
			delete(r.sets, i)
		}
		r.nextSetID = first
		return course.Course{}, err
	}
	s.courses[id] = c
	s.passwords[id] = input.EnrollmentPassword
	return c, nil
}

func (s *Store) UpdateCourse(ctx context.Context, id int64, input course.UpdateCourseInput) (course.Course, error) {
	if err := course.ValidateUpdate(input); err != nil {
		return course.Course{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.courses[id]
	if !ok {
		return course.Course{}, course.ErrNotFound
	}
	if input.Code != nil {
		for _, other := range s.courses {
			if other.ID != id && other.Code == *input.Code {
				return course.Course{}, course.ErrDuplicateCode
			}
		}
		c.Code = *input.Code
	}
	if input.Active != nil {
		c.Active = *input.Active
	}
	if input.AddDropDeadline != nil {
		c.AddDropDeadline = *input.AddDropDeadline
	}
	next, err := c.WithTeamSettings(input, s.teamsLocked(id))
	if err != nil {
		return course.Course{}, err
	}
	c = next
	if input.TeamLockDate != nil || input.ClearTeamLock {
		c.TeamLockDate = input.TeamLockDate
	}
	if c.TeamLockDate != nil && c.TeamLockDate.Before(c.AddDropDeadline) {
		return course.Course{}, course.ErrTeamLockDate
	}
	if input.Title != nil {
		c.Title = *input.Title
	}
	if input.Term != nil {
		c.Term = *input.Term
	}
	if input.Instructors != nil {
		c.Instructors = append([]course.Instructor(nil), (*input.Instructors)...)
	}
	old := s.courses[id]
	if old.TeamPolicy != c.TeamPolicy || old.MinTeamSize != c.MinTeamSize {
		for tid, t := range s.teams {
			if t.CourseID == id && (t.Status == course.Forming || t.Status == course.Pending) {
				if old.TeamPolicy == c.TeamPolicy && t.Minimum(old) == t.Minimum(c) {
					continue
				}
				t.ResetConsent()
				if c.TeamPolicy == course.InstructorPolicy {
					t.Invitations = nil
				}
				s.teams[tid] = t
			}
		}
	}
	c.UpdatedAt = time.Now()
	s.courses[id] = c
	return c, nil
}

func (s *Store) UpdateCourseActive(ctx context.Context, id int64, active bool) (course.Course, error) {
	if err := ctx.Err(); err != nil {
		return course.Course{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.courses[id]
	if !ok {
		return course.Course{}, course.ErrNotFound
	}
	c.Active = active
	c.UpdatedAt = time.Now()
	s.courses[id] = c
	return c, nil
}

func (s *Store) DeleteCourse(ctx context.Context, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.courses[id]; !ok {
		return course.ErrNotFound
	}
	if err := s.checkTeamRelease(ctx, id, 0); err != nil {
		return err
	}
	s.resources.mu.Lock()
	for setID, set := range s.resources.sets {
		if set.CourseID == id {
			delete(s.resources.sets, setID)
			delete(s.resources.certificates, setID)
		}
	}
	s.resources.mu.Unlock()
	delete(s.passwords, id)
	delete(s.courses, id)
	delete(s.enrollments, id)
	for tid, t := range s.teams {
		if t.CourseID == id {
			delete(s.teams, tid)
		}
	}
	return nil
}

func (s *Store) FindProfessorIDBySubject(ctx context.Context, subject string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.professorSubjects[subject]
	if !ok {
		return 0, course.ErrNotFound
	}
	return id, nil
}

// SeedProfessor registers a professor mapping for development and tests.
func (s *Store) SeedProfessor(subject string, id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.professorSubjects[subject] = id
	s.nextProfessorID = max(s.nextProfessorID, id+1)
	s.professors[id] = course.Professor{ID: id, KeycloakID: subject}
}

func (s *Store) SeedStudent(id int64, keycloak string, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.students[id] = course.Student{ID: id, KeycloakID: keycloak, FullName: name}
	s.nextStudentID = max(s.nextStudentID, id+1)
}

func (s *Store) ListProfessors(ctx context.Context) ([]course.Professor, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]course.Professor, 0, len(s.professors))
	for _, p := range s.professors {
		items = append(items, p)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

func (s *Store) ProfessorCourses(ctx context.Context, professorID int64) ([]course.Course, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []course.Course
	for _, c := range s.courses {
		for _, inst := range c.Instructors {
			if inst.ProfessorID == professorID {
				result = append(result, c)
				break
			}
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func (s *Store) ListStudents(ctx context.Context) ([]course.Student, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]course.Student, 0, len(s.students))
	for _, st := range s.students {
		items = append(items, st)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

func (s *Store) StudentCourses(ctx context.Context, studentID int64) ([]course.Course, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	courses := make([]course.Course, 0)
	for cid, members := range s.enrollments {
		if _, ok := members[studentID]; ok {
			if c, exists := s.courses[cid]; exists {
				courses = append(courses, c)
			}
		}
	}
	sort.Slice(courses, func(i, j int) bool { return courses[i].ID < courses[j].ID })
	return courses, nil
}

func (s *Store) EnrollStudent(ctx context.Context, courseID int64, studentID int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enrollLocked(courseID, studentID)
}

func (s *Store) enrollLocked(courseID, studentID int64) error {
	if _, ok := s.courses[courseID]; !ok {
		return course.ErrNotFound
	}
	if _, ok := s.students[studentID]; !ok {
		return course.ErrNotFound
	}
	members := s.enrollments[courseID]
	if members == nil {
		members = make(map[int64]struct{})
		s.enrollments[courseID] = members
	}
	if _, exists := members[studentID]; exists {
		return fmt.Errorf("student already enrolled")
	}
	members[studentID] = struct{}{}
	return nil
}

func (s *Store) UnenrollStudent(ctx context.Context, courseID int64, studentID int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	members, ok := s.enrollments[courseID]
	if !ok {
		return course.ErrNotFound
	}
	if _, exists := members[studentID]; !exists {
		return course.ErrNotFound
	}
	if err := s.dropTeamLocked(courseID, studentID, false); err != nil {
		return err
	}
	delete(members, studentID)
	return nil
}

// Resource store delegation

func (s *Store) CreateResourceClass(ctx context.Context, rc resource.ResourceClass) (resource.ResourceClass, error) {
	if err := ctx.Err(); err != nil {
		return resource.ResourceClass{}, err
	}
	return s.resources.CreateResourceClass(ctx, rc)
}

func (s *Store) GetResourceClass(ctx context.Context, id int64) (resource.ResourceClass, error) {
	if err := ctx.Err(); err != nil {
		return resource.ResourceClass{}, err
	}
	return s.resources.GetResourceClass(ctx, id)
}

func (s *Store) ListResourceClasses(ctx context.Context) ([]resource.ResourceClass, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.resources.ListResourceClasses(ctx)
}

func (s *Store) UpdateResourceClass(ctx context.Context, rc resource.ResourceClass) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.resources.UpdateResourceClass(ctx, rc)
}

func (s *Store) DeleteResourceClass(ctx context.Context, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.resources.DeleteResourceClass(ctx, id)
}

func (s *Store) CreateResourceSet(ctx context.Context, rs resource.ResourceSet) (resource.ResourceSet, error) {
	if err := ctx.Err(); err != nil {
		return resource.ResourceSet{}, err
	}
	return s.resources.CreateResourceSet(ctx, rs)
}

func (s *Store) GetResourceSet(ctx context.Context, id int64) (resource.ResourceSet, error) {
	if err := ctx.Err(); err != nil {
		return resource.ResourceSet{}, err
	}
	return s.resources.GetResourceSet(ctx, id)
}

func (s *Store) ListResourceSetsByCourse(ctx context.Context, courseID int64) ([]resource.ResourceSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.resources.ListResourceSetsByCourse(ctx, courseID)
}

func (s *Store) ListResourceSetsByClass(ctx context.Context, resourceClassID int64) ([]resource.ResourceSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.resources.ListResourceSetsByClass(ctx, resourceClassID)
}

func (s *Store) UpdateResourceSet(ctx context.Context, rs resource.ResourceSet) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.resources.UpdateResourceSet(ctx, rs)
}

func (s *Store) RenameResourceSet(ctx context.Context, cid, id int64, name string) error {
	return s.resources.RenameResourceSet(ctx, cid, id, name)
}

func (s *Store) RemoveResourceSet(ctx context.Context, courseID, id int64, opts resource.Removal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.resources.RemoveResourceSet(ctx, courseID, id, opts)
}

func (s *Store) CreateResource(ctx context.Context, r resource.Resource) (resource.Resource, error) {
	if err := ctx.Err(); err != nil {
		return resource.Resource{}, err
	}
	return s.resources.CreateResource(ctx, r)
}

func (s *Store) GetResource(ctx context.Context, id int64) (resource.Resource, error) {
	if err := ctx.Err(); err != nil {
		return resource.Resource{}, err
	}
	return s.resources.GetResource(ctx, id)
}

func (s *Store) ListResourcesBySet(ctx context.Context, resourceSetID int64) ([]resource.Resource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.resources.ListResourcesBySet(ctx, resourceSetID)
}

func (s *Store) UpdateResource(ctx context.Context, r resource.Resource) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.resources.UpdateResource(ctx, r)
}

func (s *Store) DeleteResource(ctx context.Context, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.resources.DeleteResource(ctx, id)
}

var _ store.Store = (*Store)(nil)

func (s *Store) FindStudentIDBySubject(ctx context.Context, subject string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id, st := range s.students {
		if st.KeycloakID == subject {
			return id, nil
		}
	}
	return 0, course.ErrNotFound
}

func (s *Store) StudentTeamIDs(ctx context.Context, courseID, studentID int64) ([]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []int64
	for id, t := range s.teams {
		if t.CourseID == courseID && t.Status != course.Disbanded && slices.Contains(t.Members, studentID) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *Store) EnsureProfessor(ctx context.Context, subject, username string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.professorSubjects[subject]; ok {
		return nil
	}
	id := s.nextProfessorID
	s.nextProfessorID++
	s.professorSubjects[subject] = id
	s.professors[id] = course.Professor{ID: id, KeycloakID: subject, Name: username, CreatedAt: time.Now()}
	return nil
}

func (s *Store) EnsureStudent(ctx context.Context, subject, username string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, student := range s.students {
		if student.KeycloakID == subject {
			return nil
		}
	}
	id := s.nextStudentID
	s.nextStudentID++
	s.students[id] = course.Student{ID: id, KeycloakID: subject, FullName: username, CreatedAt: time.Now()}
	return nil
}

func (s *Store) CourseRoster(ctx context.Context, courseID int64) ([]course.RosterEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	roster := make([]course.RosterEntry, 0, len(s.enrollments[courseID]))
	for id := range s.enrollments[courseID] {
		st := s.students[id]
		roster = append(roster, course.RosterEntry{StudentID: id, Username: st.FullName, UniversityID: st.UniversityID})
	}
	sort.Slice(roster, func(i, j int) bool { return roster[i].StudentID < roster[j].StudentID })
	return roster, ctx.Err()
}

func (s *Store) EnrollmentPassword(ctx context.Context, id int64) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.courses[id]; !ok {
		return "", course.ErrNotFound
	}
	return s.passwords[id], ctx.Err()
}

func (s *Store) SetEnrollmentPassword(ctx context.Context, id int64, password string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.courses[id]
	if !ok {
		return course.ErrNotFound
	}
	c.PasswordRequired = password != ""
	c.UpdatedAt = time.Now()
	s.courses[id] = c
	s.passwords[id] = password
	return nil
}

func (s *Store) SetSelfEnrollment(ctx context.Context, courseID, studentID int64, enrolled bool, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c, ok := s.courses[courseID]
	if !ok {
		return course.ErrNotFound
	}
	if !c.EnrollmentOpen(time.Now()) {
		return course.ErrEnrollmentClosed
	}
	if !enrolled {
		if err := s.dropTeamLocked(courseID, studentID, true); err != nil {
			return err
		}
		delete(s.enrollments[courseID], studentID)
		return nil
	}
	if err := course.CheckEnrollmentPassword(s.passwords[courseID], password); err != nil {
		return err
	}
	if _, exists := s.enrollments[courseID][studentID]; exists {
		return nil
	}
	return s.enrollLocked(courseID, studentID)
}
