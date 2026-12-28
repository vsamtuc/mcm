package http

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
)

const deadlineLayout = "2006-01-02T15:04"

func formDeadline(r *http.Request) (time.Time, error) {
	deadline, err := time.Parse(deadlineLayout, r.PostFormValue("add_drop_deadline"))
	if err != nil || deadline.IsZero() {
		return time.Time{}, course.ErrDeadlineRequired
	}
	return deadline, nil
}

func registerEnrollmentRoutes(mux *http.ServeMux, h *coursePageHandler) {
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
	mux.HandleFunc("GET /courses/{id}", withCourseID(h.detail))
	mux.HandleFunc("POST /courses/{id}", withCourseID(h.edit))
}

func withCourseID(next func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid course id")
			return
		}
		next(w, r, id)
	}
}

func (h *coursePageHandler) selfEnrollment(w http.ResponseWriter, r *http.Request, id int64) {
	join := r.Method == http.MethodPut || strings.HasSuffix(r.Pattern, "/join")
	if err := h.service.SetMyEnrollment(r.Context(), id, join); err != nil {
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
		writeJSON(w, http.StatusOK, entries)
		return
	}
	raw := r.PathValue("student")
	if r.Method == http.MethodPost {
		raw = r.PostFormValue("student_id")
	}
	student, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || student <= 0 {
		writeError(w, http.StatusBadRequest, "invalid student id")
		return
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
	Available []course.Course
	Now       time.Time
}

func (h *enrollPageHandler) renderEnrollment(w http.ResponseWriter, r *http.Request, data indexPageData) {
	mine, err := h.service.MyCourses(r.Context())
	if err != nil {
		handleCourseError(w, err)
		return
	}
	all, err := h.service.ListCourses(r.Context())
	if err != nil {
		handleCourseError(w, err)
		return
	}
	data.Courses = mine
	page := enrollmentData{indexPageData: data, Now: time.Now()}
	joined := make(map[int64]bool)
	for _, c := range mine {
		joined[c.ID] = true
	}
	for _, c := range all {
		if !joined[c.ID] && c.EnrollmentOpen(page.Now) {
			page.Available = append(page.Available, c)
		}
	}
	renderTemplate(w, "enroll", page)
}

type detailData struct {
	indexPageData
	Course course.Course
	Roster []course.RosterEntry
}

func (h *coursePageHandler) detail(w http.ResponseWriter, r *http.Request, id int64) {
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
	renderTemplate(w, "layout", detailData{indexPageData: data, Course: c, Roster: roster})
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
	_, err = h.service.UpdateCourse(r.Context(), id, course.UpdateCourseInput{Code: &code, Title: &title, Term: &term, Active: &active, AddDropDeadline: &deadline})
	if err != nil {
		handleCourseError(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/courses/%d", id), http.StatusSeeOther)
}
