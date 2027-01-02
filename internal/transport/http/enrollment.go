package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

const deadlineLayout = "2006-01-02T15:04"

func teamFields(r *http.Request) (course.UpdateCourseInput, error) {
	fields := course.UpdateCourseInput{TeamPolicy: r.PostFormValue("team_formation_policy")}
	for key, target := range map[string]**int{"min_team_size": &fields.MinTeamSize, "max_team_size": &fields.MaxTeamSize} {
		if raw := r.PostFormValue(key); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return fields, course.ErrTeamSize
			}
			*target = &n
		}
	}
	if raw := r.PostFormValue("team_lock_date"); raw != "" {
		date, err := time.Parse(deadlineLayout, raw)
		if err != nil {
			return fields, fmt.Errorf("invalid team lock date")
		}
		fields.TeamLockDate = &date
	} else {
		fields.ClearTeamLock = r.PostForm.Has("team_lock_date")
	}
	return fields, nil
}

func formDeadline(r *http.Request) (time.Time, error) {
	deadline, err := time.Parse(deadlineLayout, r.PostFormValue("add_drop_deadline"))
	if err != nil || deadline.IsZero() {
		return time.Time{}, course.ErrDeadlineRequired
	}
	return deadline, nil
}

func (h *coursePageHandler) dashboard(r *http.Request) (application.Dashboard, error) {
	ctx := r.Context()
	u, ok := auth.UserFrom(ctx)
	if !ok {
		return application.Dashboard{}, course.ErrUnauthenticated
	}
	id, err := h.service.MyAcademicID(ctx)
	if err != nil {
		return application.Dashboard{}, err
	}
	d := application.Dashboard{Username: userDisplayName(u), AcademicID: id, Roles: []string{}, Courses: []course.Course{}}
	for _, role := range []string{"admin", "professor", "student"} {
		if u.HasRole(role) {
			d.Roles = append(d.Roles, role)
		}
	}
	if isProfessor(u) {
		d.Courses, err = h.service.ManagedCourses(ctx)
	} else if u.IsStudent() {
		d.Courses, err = h.service.MyCourses(ctx)
	}
	return d, err
}

func registerEnrollmentRoutes(mux *http.ServeMux, h *coursePageHandler) {
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		d, err := h.dashboard(r)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, d)
	})
	mux.HandleFunc("GET /api/me/available-courses", func(w http.ResponseWriter, r *http.Request) {
		page, err := enrollmentPage(r, h.service)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, page.Available)
	})
	mux.HandleFunc("GET /api/me/courses", func(w http.ResponseWriter, r *http.Request) {
		courses, err := h.service.MyCourses(r.Context())
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, courses)
	})
	for _, pattern := range []string{"PUT /api/me/courses/{id}", "DELETE /api/me/courses/{id}", "POST /enroll/{id}/join", "POST /enroll/{id}/withdraw"} {
		mux.HandleFunc(pattern, withCourseID(h.selfEnrollment))
	}
	for _, pattern := range []string{"GET /api/courses/{id}/students", "PUT /api/courses/{id}/students/{student}", "DELETE /api/courses/{id}/students/{student}", "POST /courses/{id}/students/add", "POST /courses/{id}/students/remove"} {
		mux.HandleFunc(pattern, withCourseID(h.roster))
	}
	for _, pattern := range []string{"PUT /api/courses/{id}/enrollment-password", "DELETE /api/courses/{id}/enrollment-password", "POST /courses/{id}/enrollment-password"} {
		mux.HandleFunc(pattern, withCourseID(h.password))
	}
	mux.HandleFunc("POST /api/courses/{id}/enrollment-password/reveal", withCourseID(h.revealPassword))
	mux.HandleFunc("POST /courses/{id}/enrollment-password/reveal", withCourseID(h.revealPassword))
	mux.HandleFunc("GET /courses/{id}", withCourseID(h.detail))
	mux.HandleFunc("POST /courses/{id}", withCourseID(h.edit))
}

func withCourseID(next func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return withPositiveID("course", next)
}
func withPositiveID(kind string, next func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid "+kind+" id")
			return
		}
		next(w, r, id)
	}
}

func (h *coursePageHandler) revealPassword(w http.ResponseWriter, r *http.Request, id int64) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	password, err := h.service.EnrollmentPassword(r.Context(), id)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if password == "" {
		writeError(w, 404, "no enrollment password set")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, 200, map[string]string{"password": password})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, password)
}

func readPassword(w http.ResponseWriter, r *http.Request) (string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			return "", errors.New("invalid password form")
		}
		return r.PostFormValue("password"), nil
	}
	var body struct {
		Password string `json:"password"`
	}
	if r.ContentLength != 0 {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
			return "", errors.New("expected a password object")
		}
	}
	return body.Password, nil
}

func (h *coursePageHandler) password(w http.ResponseWriter, r *http.Request, id int64) {
	password, err := readPassword(w, r)
	clear := r.Method == http.MethodDelete || (r.Method == http.MethodPost && r.PostFormValue("clear") == "yes")
	if clear {
		password = ""
	} else if err == nil && password == "" {
		err = errors.New("enter an enrollment password")
	}
	if err == nil {
		err = h.service.SetEnrollmentPassword(r.Context(), id, password)
	}
	if r.Method == http.MethodPost {
		if err != nil {
			h.renderDetail(w, r, id, err.Error())
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/courses/%d", id), http.StatusSeeOther)
		return
	}
	if err != nil {
		handleCourseError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *coursePageHandler) selfEnrollment(w http.ResponseWriter, r *http.Request, id int64) {
	join := r.Method == http.MethodPut || strings.HasSuffix(r.Pattern, "/join")
	var password string
	if join {
		var err error
		password, err = readPassword(w, r)
		if err != nil {
			handleCourseError(w, err)
			return
		}
	}
	if err := h.service.SetMyEnrollment(r.Context(), id, join, password); err != nil {
		if r.Method == http.MethodPost && errors.Is(err, course.ErrEnrollmentPassword) {
			http.Redirect(w, r, fmt.Sprintf("/enroll?retry=%d", id), http.StatusSeeOther)
			return
		}
		handleCourseError(w, err)
		return
	}
	if r.Method == http.MethodPost {
		http.Redirect(w, r, "/enroll", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *coursePageHandler) roster(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		entries, err := h.service.CourseRoster(r.Context(), id)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		if r.URL.Query().Get("unassigned") == "true" {
			teams, err := h.service.ListTeams(r.Context(), id)
			if err != nil {
				handleCourseError(w, err)
				return
			}
			entries = unassigned(entries, teams)
		}
		writeJSON(w, http.StatusOK, entries)
		return
	}
	var student int64
	var err error
	// An @ prefix distinguishes usernames (including numeric ones) from IDs.
	apiName := strings.HasPrefix(r.PathValue("student"), "@")
	if apiName || (r.Method == http.MethodPost && strings.HasSuffix(r.Pattern, "/add")) {
		d, e := h.service.CourseDirectory(r.Context(), id)
		if e != nil {
			handleCourseError(w, e)
			return
		}
		username := strings.TrimPrefix(r.PathValue("student"), "@")
		if !apiName {
			username = r.PostFormValue("username")
		}
		student = d.Students.Resolve(username)
		if student == 0 {
			const message = "Enter a unique student username. The student must sign in to MCM first."
			if apiName {
				writeError(w, http.StatusBadRequest, message)
			} else {
				h.renderDetail(w, r, id, message)
			}
			return
		}
	} else {
		raw := r.PathValue("student")
		if r.Method == http.MethodPost {
			raw = r.PostFormValue("student_id")
		}
		student, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || student <= 0 {
			writeError(w, http.StatusBadRequest, "invalid student id")
			return
		}
	}
	if r.Method == http.MethodPut || strings.HasSuffix(r.Pattern, "/add") {
		_, err = h.service.EnrollStudentInCourse(r.Context(), id, student)
	} else {
		_, err = h.service.UnenrollStudentFromCourse(r.Context(), id, student)
	}
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if r.Method == http.MethodPost {
		http.Redirect(w, r, fmt.Sprintf("/courses/%d", id), http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type enrollmentData struct {
	indexPageData
	Retry     int64
	Available []course.Course
	Now       time.Time
}

func (h *enrollPageHandler) renderEnrollment(w http.ResponseWriter, r *http.Request, data indexPageData) {
	page, err := enrollmentPage(r, h.service)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	page.Retry, _ = strconv.ParseInt(r.URL.Query().Get("retry"), 10, 64)
	data.Courses = page.Courses
	page.indexPageData = data
	renderTemplate(w, "enroll", page)
}

func enrollmentPage(r *http.Request, svc application.Service) (enrollmentData, error) {
	mine, err := svc.MyCourses(r.Context())
	if err != nil {
		return enrollmentData{}, err
	}
	all, err := svc.ListCourses(r.Context())
	if err != nil {
		return enrollmentData{}, err
	}
	page := enrollmentData{Now: time.Now(), Available: []course.Course{}}
	page.Courses = mine
	joined := make(map[int64]bool)
	for _, c := range mine {
		joined[c.ID] = true
	}
	for _, c := range all {
		if !joined[c.ID] && c.EnrollmentOpen(page.Now) {
			page.Available = append(page.Available, c)
		}
	}
	return page, nil
}

type detailData struct {
	Classes     []resource.ResourceClass
	Targets     map[int64][]resource.ProvisionerInfo
	TargetNames map[int64]string
	TeamSets    []resource.TeamSet
	indexPageData
	Course                           course.Course
	Roster                           []course.RosterEntry
	Professors                       course.Usernames
	StudentOptions, ProfessorOptions []string
	Error                            string
}

func (h *coursePageHandler) detail(w http.ResponseWriter, r *http.Request, id int64) {
	h.renderDetail(w, r, id, "")
}

func (h *coursePageHandler) renderDetail(w http.ResponseWriter, r *http.Request, id int64, message string) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		http.Redirect(w, r, LoginPath, http.StatusFound)
		return
	}
	roster, err := h.service.CourseRoster(r.Context(), id)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	c, err := h.service.GetCourse(r.Context(), id)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	data := defaultIndexPageData(h.devel)
	applyUserToIndex(&data, u)
	data.Title = c.Code + " · " + c.Title
	data.ContentTemplate = "detail_content"
	d, err := h.service.CourseDirectory(r.Context(), id)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	page := detailData{indexPageData: data, Course: c, Roster: roster, Professors: d.Professors, Error: message}
	for _, st := range roster {
		delete(d.Students, st.StudentID)
	}
	for _, name := range d.Students {
		page.StudentOptions = append(page.StudentOptions, name)
	}
	for pid, name := range d.Professors {
		if !slices.ContainsFunc(c.Instructors, func(i course.Instructor) bool { return i.ProfessorID == pid }) {
			page.ProfessorOptions = append(page.ProfessorOptions, name)
		}
	}
	page.Classes, err = h.service.ListResourceClasses(r.Context())
	if err != nil {
		handleCourseError(w, err)
		return
	}
	page.Targets = map[int64][]resource.ProvisionerInfo{}
	page.TargetNames = map[int64]string{}
	for _, class := range page.Classes {
		targets, e := h.service.CourseProvisioners(r.Context(), id, class.ID)
		if e != nil {
			handleCourseError(w, e)
			return
		}
		page.Targets[class.ID] = targets
		for _, p := range targets {
			page.TargetNames[p.ID] = p.Name
		}
	}
	page.TeamSets, err = h.teamSets(r.Context(), id)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	slices.Sort(page.StudentOptions)
	slices.Sort(page.ProfessorOptions)
	renderTemplate(w, "layout", page)
}

func (h *coursePageHandler) edit(w http.ResponseWriter, r *http.Request, id int64) {
	deadline, err := formDeadline(r)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	active, err := strconv.ParseBool(r.PostFormValue("active"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid course status")
		return
	}
	code, title, term := strings.TrimSpace(r.PostFormValue("code")), strings.TrimSpace(r.PostFormValue("title")), strings.TrimSpace(r.PostFormValue("term"))
	input, err := teamFields(r)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	input.Code, input.Title, input.Term = &code, &title, &term
	input.Active, input.AddDropDeadline = &active, &deadline
	_, err = h.service.UpdateCourse(r.Context(), id, input)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/courses/%d", id), http.StatusSeeOther)
}
