package http

import (
	"errors"
	"net/http"

	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/course"
)

func registerRoleRoutes(mux *http.ServeMux, svc application.Service) {
	mux.HandleFunc("GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		user, err := svc.LookupUser(r.Context(), r.URL.Query().Get("username"))
		if err != nil {
			roleError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, user)
	})
	change := http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := svc.SetUserRole(r.Context(), r.PathValue("id"), r.PathValue("role"), r.Method == http.MethodPut)
		if err != nil {
			roleError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("PUT /api/users/{id}/roles/{role}", change)
	mux.Handle("DELETE /api/users/{id}/roles/{role}", change)
}

func roleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, course.ErrUnauthenticated), errors.Is(err, course.ErrForbidden):
		handleCourseError(w, err)
	case errors.Is(err, application.ErrDirectoryUnavailable):
		writeError(w, http.StatusServiceUnavailable, application.ErrDirectoryUnavailable.Error())
	case errors.Is(err, application.ErrDirectoryUser):
		writeError(w, http.StatusNotFound, application.ErrDirectoryUser.Error())
	case errors.Is(err, application.ErrRoleInput):
		writeError(w, http.StatusBadRequest, application.ErrRoleInput.Error())
	case errors.Is(err, application.ErrInheritedRole), errors.Is(err, application.ErrSelfDemotion):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusBadGateway, application.ErrDirectoryRequest.Error())
	}
}
