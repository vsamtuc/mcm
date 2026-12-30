package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func registerProvisionerRoutes(mux *http.ServeMux, h *coursePageHandler) {
	mux.HandleFunc("GET /api/courses/{id}/provisioners", withCourseID(func(w http.ResponseWriter, r *http.Request, cid int64) {
		class, err := strconv.ParseInt(r.URL.Query().Get("class_id"), 10, 64)
		if err != nil || class <= 0 {
			writeError(w, 400, "expected class_id")
			return
		}
		targets, err := h.service.CourseProvisioners(r.Context(), cid, class)
		if err != nil {
			provisionerError(w, err)
			return
		}
		writeJSON(w, 200, targets)
	}))
	mux.HandleFunc("GET /provisioners", func(w http.ResponseWriter, r *http.Request) { h.provisionerPage(w, r, "", "") })
	for pattern, action := range map[string]string{
		"GET /api/provisioner-types":         "types",
		"GET /api/provisioners":              "list",
		"GET /api/provisioners/{id}":         "get",
		"POST /api/provisioners":             "create",
		"PUT /api/provisioners/{id}":         "update",
		"DELETE /api/provisioners/{id}":      "remove",
		"POST /api/provisioners/{id}/health": "health",
		"POST /provisioners":                 "create",
		"POST /provisioners/{id}/update":     "update",
		"POST /provisioners/{id}/remove":     "remove",
		"POST /provisioners/{id}/health":     "health",
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control",
				"no-store")
			ctx := r.Context()
			u, ok := auth.UserFrom(ctx)
			if !ok {
				handleCourseError(w, course.ErrUnauthenticated)
				return
			}
			if !isAdmin(u) {
				handleCourseError(w, course.ErrForbidden)
				return
			}
			form := !strings.HasPrefix(r.URL.Path, "/api/")
			var id int64
			var err error
			if raw := r.PathValue("id"); raw != "" {
				id, err = strconv.ParseInt(raw, 10, 64)
				if err != nil || id < 0 {
					writeError(w, 400, "invalid provisioner id")
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, 65536)
			var in resource.ProvisionerInput
			if form {
				if r.ParseForm() != nil {
					writeError(w, 400, "invalid form")
					return
				}
				if action == "remove" && r.PostForm.Get("confirm") != "remove" {
					writeError(w, 400, "confirmation required")
					return
				}
				in.Name = r.PostForm.Get("name")
				in.Type = r.PostForm.Get("type")
				if spec := r.PostForm.Get("spec"); spec != "" {
					in.Spec = json.RawMessage(spec)
				}
			} else if action == "create" || action == "update" {
				dec := json.NewDecoder(r.Body)
				dec.DisallowUnknownFields()
				if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
					writeError(w, 400, "invalid provisioner input")
					return
				}
			}
			var out any
			status := 200
			switch action {
			case "types":
				out, err = h.service.ProvisionerTypes(ctx)
			case "list":
				out, err = h.service.ListProvisioners(ctx)
			case "get":
				out, err = h.service.Provisioner(ctx, id)
			case "create":
				out, err = h.service.CreateProvisioner(ctx, in)
				status = 201
			case "update":
				err = h.service.UpdateProvisioner(ctx, id, in)
				status = 204
			case "remove":
				err = h.service.DeleteProvisioner(ctx, id)
				status = 204
			case "health":
				err = h.service.CheckProvisioner(ctx, id)
				out = map[string]bool{"healthy": true}
			}
			if err != nil {
				if form {
					_, msg := provisionerStatus(err)
					h.provisionerPage(w, r, "", msg)
				} else {
					provisionerError(w, err)
				}
				return
			}
			if form {
				if action == "health" {
					h.provisionerPage(w, r, "Provisioner #"+r.PathValue("id")+" is healthy.",
						"")
					return
				}
				http.Redirect(w, r, "/provisioners", 303)
				return
			}
			if status == 204 {
				w.WriteHeader(status)
				return
			}
			writeJSON(w, status, out)
		})
	}
}

func provisionerStatus(err error) (int, string) {
	switch {
	case errors.Is(err, resource.ErrBuiltin),
		errors.Is(err, resource.ErrDuplicateName),
		errors.Is(err, resource.ErrInUse),
		errors.Is(err, resource.ErrBusy):
		return 409, err.Error()
	case errors.Is(err, resource.ErrProvisionerInput):
		return 400, resource.ErrProvisionerInput.Error()
	case errors.Is(err, course.ErrForbidden):
		return 403, course.ErrForbidden.Error()
	case errors.Is(err, course.ErrUnauthenticated):
		return 401, course.ErrUnauthenticated.Error()
	case errors.Is(err, resource.ErrNotFound), errors.Is(err, course.ErrNotFound):
		return 404, "not found"
	case errors.Is(err, resource.ErrSecretsUnavailable),
		errors.Is(err, resource.ErrUnhealthy),
		errors.Is(err, resource.ErrUnavailable):
		return 503, err.Error()
	}
	return 500, "provisioner operation failed"
}

func provisionerError(w http.ResponseWriter, err error) {
	status, msg := provisionerStatus(err)
	writeError(w, status, msg)
}

func (h *coursePageHandler) provisionerPage(w http.ResponseWriter, r *http.Request, message, failure string) {
	w.Header().Set("Cache-Control",
		"no-store")
	ctx := r.Context()
	u, ok := auth.UserFrom(ctx)
	if !ok {
		http.Redirect(w, r, LoginPath, 302)
		return
	}
	types, err := h.service.ProvisionerTypes(ctx)
	if err != nil {
		provisionerError(w, err)
		return
	}
	targets, err := h.service.ListProvisioners(ctx)
	if err != nil {
		provisionerError(w, err)
		return
	}
	page := struct {
		indexPageData
		Types            []resource.ProvisionerType
		Targets          []resource.ProvisionerDetail
		Message, Failure string
	}{indexPageData: defaultIndexPageData(h.devel), Types: types, Message: message, Failure: failure}
	for _, p := range targets {
		target, err := h.service.Provisioner(ctx, p.ID)
		if err != nil {
			provisionerError(w, err)
			return
		}
		page.Targets = append(page.Targets, target)
	}
	applyUserToIndex(&page.indexPageData, u)
	page.ContentTemplate = "provisioners_content"
	page.Title = "Provisioners"
	renderTemplate(w, "layout", page)
}
