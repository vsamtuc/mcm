package http

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/pkg/auth"
)

func TestCourseEnrollmentWorkflow(t *testing.T) {
	mux, err := NewMux(func() bool { return true }, service.New(memory.New()), AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	prof := auth.User{Subject: "prof", Roles: []string{"professor", "student"}}
	other := auth.User{Subject: "other", Roles: []string{"professor"}}
	admin := auth.User{Subject: "admin", Roles: []string{"admin", "student"}}
	student := auth.User{Subject: "private-subject", Username: "Alice", Roles: []string{"student"}}
	request := func(u auth.User, method, path, body string, status int, contains ...string) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasPrefix(path, "/api/") {
			r.Header.Set("Content-Type", "application/json")
		}
		r = r.WithContext(auth.WithUser(r.Context(), u))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		result := w.Body.String()
		if (strings.HasSuffix(path, "/reveal") || strings.HasPrefix(path, "/api/manifests/courses/")) && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("private response allows caching")
		}
		if w.Code != status || strings.Contains(result, "template rendering error") {
			t.Fatalf("%s %s got %d want %d %s", method, path, w.Code, status, result)
		}
		for _, value := range contains {
			if !strings.Contains(result, value) {
				t.Fatalf("%s missing %q in %s", path, value, result)
			}
		}
		return result
	}
	form := "code=CS101&title=Systems&term=Fall"
	request(prof, "POST", "/api/courses", `{"code":"CS101","title":"Systems","term":"Fall"}`, 400, "deadline")
	request(prof, "POST", "/courses", form, 200, "deadline")
	form += "&add_drop_deadline=" + time.Now().UTC().Add(24*time.Hour).Format(deadlineLayout)
	request(prof, "POST", "/courses", form, 302)
	request(prof, "GET", "/courses", "", 200, "CS101")
	request(prof, "GET", "/courses/1", "", 200, "prof · primary", "Professor username", "Student username", "Students (0)")
	request(prof, "GET", "/", "", 200, "CS101", "MCM professor ID")
	if strings.Contains(request(other, "GET", "/courses", "", 200), "CS101") {
		t.Fatal("unassigned professor manages course")
	}
	request(other, "GET", "/courses/1", "", 403)
	request(other, "PUT", "/api/courses/1", `{"active":false}`, 403)
	request(student, "GET", "/enroll", "", 200, "/enroll/1/join")
	request(student, "POST", "/enroll/1/join", "student_id=999", 303)
	request(student, "PUT", "/api/me/courses/1", "", 204)
	request(student, "GET", "/api/me/courses", "", 200, "CS101")
	request(student, "GET", "/", "", 200, "CS101", "MCM student ID")
	request(student, "GET", "/enroll", "", 200, "/enroll/1/withdraw")
	request(student, "GET", "/api/courses/1/students", "", 403)
	request(student, "PUT", "/api/courses/1/students/2", "", 403)
	request(other, "GET", "/api/courses/1/students", "", 403)
	for _, u := range []auth.User{admin, prof} {
		request(u, "PUT", "/api/me/courses/1", "", 403)
		request(u, "GET", "/courses/1", "", 200, "Students (1)", "Alice")
		if strings.Contains(request(u, "GET", "/api/courses/1/students", "", 200, "Alice"), student.Subject) {
			t.Fatal("leaked subject")
		}
	}
	request(prof, "POST", "/courses/1", form+"&active=false", 303)
	request(student, "DELETE", "/api/me/courses/1", "", 409)
	request(student, "GET", "/enroll", "", 200, "Inactive")
	request(prof, "PUT", "/api/courses/1", `{"active":true,"add_drop_deadline":"2001-01-01T00:00:00Z"}`, 200)
	request(student, "POST", "/enroll/1/withdraw", "", 409)
	request(admin, "DELETE", "/api/courses/1/students/1", "", 204)
	request(student, "PUT", "/api/me/courses/1", "", 409)
	request(prof, "GET", "/courses/1", "", 200, `<option value="Alice">`, `<option value="other">`)
	request(prof, "POST", "/courses/1/students/add", "username=unknown", 200, "unique student username")
	request(prof, "POST", "/courses/1/students/add", "username=alice", 303)
	request(prof, "POST", "/courses/1/instructors", "username=other&role=assistant", 303)
	request(prof, "GET", "/courses/1", "", 200, "other · assistant")
	request(prof, "POST", "/courses/1", form+"&active=true", 303)
	request(student, "POST", "/enroll/1/withdraw", "", 303)
	request(student, "GET", "/api/me/courses", "", 200, "[]")
	request(prof, "GET", "/courses/1", "", 200, "Students (0)")
	request(student, "PUT", "/api/me/courses/999", "", 404)

	const policy = "/api/courses/1/enrollment-password"
	const join = "/api/me/courses/1"
	request(student, "PUT", policy, `{"password":"grape"}`, 403)
	request(other, "PUT", policy, `{"password":"grape"}`, 403)
	request(prof, "PUT", policy, `{"password":""}`, 400)
	request(prof, "PUT", policy, `{"password":"grape"}`, 204)
	request(student, "GET", "/enroll", "", 200, `type="password"`)
	request(student, "POST", policy+"/reveal", "", 403)
	request(other, "POST", policy+"/reveal", "", 403)
	request(other, "GET", "/api/manifests/courses/CS101", "", 404)
	request(student, "GET", "/api/manifests/courses/CS101", "", 403)
	request(prof, "GET", "/api/manifests/courses/CS101", "", 200, `"enrollment_password":"grape"`)
	request(admin, "POST", policy+"/reveal", "", 200, `"password":"grape"`)
	request(prof, "POST", "/courses/1/enrollment-password/reveal", "", 200, "grape")
	if strings.Contains(request(prof, "GET", "/courses/1", "", 200, "Show enrollment password"), "grape") {
		t.Fatal("password in page source")
	}
	request(student, "PUT", join, "", 403, "password")
	request(student, "PUT", join, `{"password":"wrong"}`, 403)
	request(student, "POST", "/enroll/1/join", "password=wrong", 303)
	request(student, "GET", "/enroll?retry=1", "", 200, "try again")
	request(prof, "GET", "/courses/1", "", 200, "Students (0)", "Remove password")
	for _, path := range []string{"/api/me/available-courses", "/api/courses/1", "/enroll"} {
		body := request(student, "GET", path, "", 200)
		if strings.Contains(body, "grape") {
			t.Fatal("exposed password")
		}
	}
	request(student, "POST", "/enroll/1/join", "password=grape", 303)
	request(prof, "POST", "/courses/1/enrollment-password", "password=plum", 303)
	request(student, "GET", "/api/me/courses", "", 200, "CS101", `"password_required":true`)
	request(student, "DELETE", join, "", 204)
	request(student, "PUT", join, `{"password":"grape"}`, 403)
	request(student, "PUT", join, `{"password":"plum"}`, 204)
	request(student, "DELETE", join, "", 204)
	request(prof, "POST", "/courses/1/students/add", "username=Alice", 303)
	request(prof, "GET", "/courses/1", "", 200, "Students (1)")
	request(student, "DELETE", join, "", 204)
	request(other, "DELETE", policy, "", 403)
	request(admin, "DELETE", policy, "", 204)
	request(prof, "POST", policy+"/reveal", "", 404)
	request(student, "PUT", join, "", 204)
	request(student, "GET", "/api/me/courses", "", 200, `"password_required":false`)
	r := httptest.NewRequest("POST", "/enroll/1/join", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), student)))
	if w.Code != 403 {
		t.Fatalf("cross-site request got %d", w.Code)
	}
}
