package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vsamtuc/mcm/internal/document"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func registerResourceRoutes(mux *http.ServeMux, h *coursePageHandler) {
	mux.HandleFunc("GET /courses/{id}/resources", withCourseID(h.resourcesPage))
	mux.HandleFunc("POST /courses/{id}/resources", withCourseID(h.resourcesPage))
	mux.HandleFunc("POST /api/courses/{id}/grants/{grant}/secrets", withCourseID(h.revealSecrets))
	mux.HandleFunc("POST /courses/{id}/grants/{grant}/secrets", withCourseID(h.revealSecrets))
	mux.HandleFunc("GET /api/courses/{id}/grants", withCourseID(func(w http.ResponseWriter, r *http.Request, cid int64) {
		items, err := h.service.Grants(r.Context(), cid)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, 200, items)
	}))
	mux.HandleFunc("POST /api/courses/{id}/team-sets/{set}/acquire", withCourseID(h.grantAction))
	mux.HandleFunc("GET /api/courses/{id}/grants/release-all", withCourseID(h.releaseAll))
	mux.HandleFunc("POST /api/courses/{id}/grants/release-all", withCourseID(h.releaseAll))
	mux.HandleFunc("DELETE /api/courses/{id}/grants/{grant}", withCourseID(h.grantAction))
	mux.HandleFunc("POST /courses/{id}/team-sets/{set}/acquire", withCourseID(h.grantAction))
	mux.HandleFunc("POST /courses/{id}/grants/{grant}/release", withCourseID(h.grantAction))
	mux.HandleFunc("POST /api/resource-spec/convert", convertSpec)
	mux.HandleFunc("GET /api/resource-classes/{id}/schemas/{kind}", withPositiveID("class", func(w http.ResponseWriter, r *http.Request, id int64) {
		schemas, err := h.service.ResourceSchemas(r.Context(), id)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		switch r.PathValue("kind") {
		case "set":
			writeJSON(w, 200, schemas.SetSpec)
		case "resource":
			writeJSON(w, 200, schemas.ResourceSpec)
		case "secrets":
			if len(schemas.ResourceSecrets) == 0 {
				writeError(w, 404, "no secrets schema")
				return
			}
			writeJSON(w, 200, schemas.ResourceSecrets)
		case "status":
			writeJSON(w, 200, schemas.ResourceStatus)
		default:
			writeError(w, 400, "expected set, resource, status or secrets")
		}
	}))
	mux.HandleFunc("GET /api/resource-classes", func(w http.ResponseWriter, r *http.Request) {
		classes, err := h.service.ListResourceClasses(r.Context())
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, 200, classes)
	})
	mux.HandleFunc("GET /api/courses/{id}/team-sets", withCourseID(func(w http.ResponseWriter, r *http.Request, cid int64) {
		sets, err := h.teamSets(r.Context(), cid)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		c, err := h.service.GetCourse(r.Context(), cid)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		for i := range sets {
			sets[i].CourseInactive = !c.Active
		}
		writeJSON(w, 200, sets)
	}))
	mux.HandleFunc("PUT /api/courses/{id}/team-sets/{set}/name", withCourseID(h.renameTeamSet))
	mux.HandleFunc("POST /courses/{id}/team-sets/{set}/rename", withCourseID(h.renameTeamSet))
	mux.HandleFunc("DELETE /api/courses/{id}/team-sets/{set}", withCourseID(h.removeTeamSet))
	mux.HandleFunc("POST /courses/{id}/team-sets/{set}/remove", withCourseID(h.removeTeamSet))
	mux.HandleFunc("POST /api/courses/{id}/team-sets", withCourseID(h.createTeamSet))
	mux.HandleFunc("POST /courses/{id}/team-sets", withCourseID(h.createTeamSet))
}

func (h *coursePageHandler) teamSets(ctx context.Context, cid int64) ([]resource.TeamSet, error) {
	sets, err := h.service.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return nil, err
	}
	classes, err := h.service.ListResourceClasses(ctx)
	if err != nil {
		return nil, err
	}
	u, _ := auth.UserFrom(ctx)
	result := make([]resource.TeamSet, 0)
	for _, set := range sets {
		if !set.OwnerType.Supported() {
			continue
		}
		for _, class := range classes {
			if class.ID == set.ResourceClassID {
				limit, err := set.OwnerLimit()
				if err != nil {
					return nil, err
				}
				var count *int
				var plan *resource.RemovalPlan
				if isProfessor(u) {
					count = &set.AllocationCount
					p := resource.Plan(set.ID, sets)
					plan = &p
				}
				result = append(result, resource.TeamSet{
					SetName: set.Name, ExpiresAt: set.ExpiresAt, OwnerType: set.OwnerType,
					Plan: plan, Dependencies: set.Dependencies, ProvisionerID: set.ProvisionerID,
					Deleting: set.Deleting, AllocationCount: count, ID: set.ID,
					ClassID: class.ID, Name: class.Name, Version: class.Version, Limit: limit,
				})
				break
			}
		}
	}
	return result, nil
}

func (h *coursePageHandler) createTeamSet(w http.ResponseWriter, r *http.Request, cid int64) {
	var in struct {
		Name          string                     `json:"name"`
		ExpiresAt     *time.Time                 `json:"expires_at"`
		OwnerType     resource.ResourceOwnerType `json:"owner_type"`
		Dependencies  resource.Bindings          `json:"dependencies,omitempty"`
		ClassID       int64                      `json:"class_id"`
		ProvisionerID int64                      `json:"provisioner_id"`
		Limit         *int                       `json:"limit"`
		Spec          json.RawMessage            `json:"spec"`
	}
	form := r.Pattern == "POST /courses/{id}/team-sets"
	if form {
		// A URL-encoded byte can occupy three bytes in a form body.
		r.Body = http.MaxBytesReader(w, r.Body, 4*document.SpecLimit)
		if r.ParseForm() != nil {
			writeError(w, 400, "invalid or oversized resource set form")
			return
		}
		var err error
		in.Dependencies, err = formBindings(r)
		if err != nil {
			writeError(w, 400, "invalid dependency")
			return
		}
		in.Name = r.PostFormValue("name")
		in.OwnerType = resource.ResourceOwnerType(r.PostFormValue("owner_type"))
		in.ClassID, _ = strconv.ParseInt(r.PostFormValue("class_id"), 10, 64)
		if raw := r.PostFormValue("provisioner_id"); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				writeError(w, 400, "invalid provisioner")
				return
			}
			in.ProvisionerID = id
		}
		if raw := r.PostFormValue("limit"); raw != "" {
			limit, e := strconv.Atoi(raw)
			if e != nil {
				writeError(w, 400, "invalid limit")
				return
			}
			in.Limit = &limit
		}
		if raw := r.PostFormValue("expires_at"); raw != "" {
			end, err := time.Parse(deadlineLayout, raw)
			if err != nil {
				writeError(w, 400, "invalid UTC expiration")
				return
			}
			in.ExpiresAt = &end
		}
		if raw := r.PostFormValue("spec"); raw != "" {
			if len(raw) > document.SpecLimit {
				writeError(w, 400, "spec exceeds 64 KiB")
				return
			}
			in.Spec, err = document.JSON([]byte(raw))
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
	} else {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, document.SpecLimit+4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || len(in.Spec) > document.SpecLimit {
			writeError(w, 400, "invalid team set")
			return
		}
	}
	if in.ProvisionerID < 0 {
		writeError(w, 400, "invalid provisioner")
		return
	}
	if in.ClassID <= 0 || (in.Limit != nil && *in.Limit < 1) {
		writeError(w, 400, "choose a class and a positive limit")
		return
	}
	spec := map[string]any{}
	if len(in.Spec) > 0 {
		if err := json.Unmarshal(in.Spec, &spec); err != nil || spec == nil {
			writeError(w, 400, "spec must be a JSON object")
			return
		}
	}
	if in.Limit != nil {
		if _, exists := spec["limit"]; exists {
			writeError(w, 400, "provide the limit only once")
			return
		}
		spec["limit"] = *in.Limit
	}
	if in.OwnerType == "" {
		in.OwnerType = resource.OwnerTypeTeam
	}
	set, err := h.service.CreateResourceSet(r.Context(), cid, in.Name, in.ClassID,
		in.ProvisionerID, in.OwnerType, spec, in.Dependencies, in.ExpiresAt)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if form {
		http.Redirect(w, r, fmt.Sprintf("/courses/%d#resources", cid), 303)
		return
	}
	writeJSON(w, 201, struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}{set.ID, set.Name})
}

func (h *coursePageHandler) renameTeamSet(w http.ResponseWriter, r *http.Request, cid int64) {
	id, err := strconv.ParseInt(r.PathValue("set"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, 400, "invalid resource set id")
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	form := r.Method == http.MethodPost
	if form {
		input.Name = r.PostFormValue("name")
	} else {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, 400, "expected a resource set name")
			return
		}
	}
	err = h.service.RenameResourceSet(r.Context(), cid, id, input.Name)
	if form && (errors.Is(err, resource.ErrSetName) || errors.Is(err, resource.ErrInvalidSetName)) {
		h.renderDetail(w, r, cid, err.Error())
		return
	}
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if form {
		http.Redirect(w, r, fmt.Sprintf("/courses/%d#resources", cid), 303)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *coursePageHandler) removeTeamSet(w http.ResponseWriter, r *http.Request, cid int64) {
	id, err := strconv.ParseInt(r.PathValue("set"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, 400, "invalid resource set id")
		return
	}
	form := r.Method == http.MethodPost
	opts := resource.Removal{Cascade: r.URL.Query().Get("cascade") == "true"}
	if form {
		count, err := strconv.Atoi(r.PostFormValue("count"))
		if err != nil || count < 0 || r.PostFormValue("confirm") != "remove" {
			writeError(w, 400, "confirm resource set removal")
			return
		}
		opts.Expected = &count
		opts.Cascade = r.PostFormValue("cascade") == "yes"
		opts.ExpectedSets = r.PostFormValue("sets")
		if opts.Cascade && opts.ExpectedSets == "" {
			writeError(w, 400, "review dependent sets")
			return
		}
	}
	err = h.service.RemoveResourceSet(r.Context(), cid, id, opts)
	if form && (errors.Is(err, resource.ErrSetChanged) || errors.Is(err, resource.ErrDependentSets)) {
		h.renderDetail(w, r, cid, err.Error())
		return
	}
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if form {
		http.Redirect(w, r, fmt.Sprintf("/courses/%d#resources", cid), http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func formBindings(r *http.Request) (resource.Bindings, error) {
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	out := resource.Bindings{}
	for key, values := range r.PostForm {
		name, ok := strings.CutPrefix(key, "dependency.")
		if !ok {
			continue
		}
		if len(values) != 1 || name == "" {
			return nil, resource.ErrDependency
		}
		if values[0] == "" {
			continue
		}
		id, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || id <= 0 {
			return nil, resource.ErrDependency
		}
		out[name] = id
	}
	return out, nil
}

func (h *coursePageHandler) grantAction(w http.ResponseWriter, r *http.Request, cid int64) {
	form := !strings.HasPrefix(r.URL.Path, "/api/")
	raw := r.PathValue("set")
	acquire := raw != ""
	if !acquire {
		raw = r.PathValue("grant")
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeError(w, 400, "invalid resource ID")
		return
	}
	var grant resource.Grant
	if acquire {
		if !form && r.ContentLength != 0 {
			var in struct {
				Username string `json:"username"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || strings.TrimSpace(in.Username) == "" {
				writeError(w, 400, "expected an enrolled student's username")
				return
			}
			grant, err = h.service.AcquireGrantForStudent(r.Context(), cid, id, in.Username)
		} else {
			grant, err = h.service.AcquireGrant(r.Context(), cid, id)
		}
	} else {
		cascade := r.URL.Query().Get("cascade") == "true"
		if form {
			cascade = r.PostFormValue("cascade") == "yes"
		}
		err = h.service.ReleaseGrant(r.Context(), cid, id, cascade)
	}
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if form {
		http.Redirect(w, r, fmt.Sprintf("/courses/%d/teams#personal", cid), 303)
		return
	}
	if acquire {
		writeJSON(w, 201, grant)
	} else {
		w.WriteHeader(202)
	}
}

func (h *coursePageHandler) releaseAll(w http.ResponseWriter, r *http.Request, cid int64) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		plan, err := h.service.PreviewGrantReleases(r.Context(), cid)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, 200, plan)
		return
	}
	var in struct {
		resource.ReleasePlan
		Confirm bool `json:"confirm"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !in.Confirm || in.Count < 0 || in.Snapshot == "" {
		writeError(w, 400, "confirm release with the course grant count and snapshot")
		return
	}
	if err := h.service.ReleaseAllGrants(r.Context(), cid, in.ReleasePlan); err != nil {
		handleCourseError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *coursePageHandler) revealSecrets(w http.ResponseWriter, r *http.Request, cid int64) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	id, err := strconv.ParseInt(r.PathValue("grant"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, 400, "invalid grant")
		return
	}
	secrets, err := h.service.GrantSecrets(r.Context(), cid, id)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		var credentials struct{ Kubeconfig json.RawMessage }
		if json.Unmarshal(secrets, &credentials) == nil && len(credentials.Kubeconfig) > 0 {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="mcm-grant-%d.kubeconfig"`, id))
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(credentials.Kubeconfig)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "Private credentials for grant #%d. Close this page when finished.\n\n%s\n", id, secrets)
		return
	}
	writeJSON(w, 200, secrets)
}

// convertSpec shares the CLI parser with the browser's structured editor.
func convertSpec(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, document.SpecLimit))
	if err != nil {
		writeError(w, 400, "spec exceeds 64 KiB")
		return
	}
	spec, err := document.JSON(raw)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if r.URL.Query().Get("format") == "yaml" {
		b, err := document.YAML(spec)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(b)
		return
	}
	writeJSON(w, 200, spec)
}
