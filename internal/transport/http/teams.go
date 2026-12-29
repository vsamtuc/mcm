package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
)

func registerTeamRoutes(mux *http.ServeMux, h *coursePageHandler) {
	mux.HandleFunc("GET /api/courses/{id}/teams", withCourseID(func(w http.ResponseWriter, r *http.Request, id int64) {
		teams, err := h.service.ListTeams(r.Context(), id)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, teams)
	}))
	mux.HandleFunc("POST /api/courses/{id}/teams", withCourseID(func(w http.ResponseWriter, r *http.Request, id int64) {
		var change course.TeamChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		dec.DisallowUnknownFields()
		if dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, 400, "invalid team change")
			return
		}
		team, err := h.service.ChangeTeam(r.Context(), id, change)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, team)
	}))
	mux.HandleFunc("GET /courses/{id}/teams", withCourseID(h.teamPage))
	mux.HandleFunc("POST /courses/{id}/teams", withCourseID(h.teamPage))
}

type teamPageData struct {
	indexPageData
	Course        course.Course
	Teams         []course.Team
	Open, HasTeam bool
	Unassigned    []course.RosterEntry
	Names         course.Usernames
	Error         string
}

func (h *coursePageHandler) teamPage(w http.ResponseWriter, r *http.Request, cid int64) {
	ctx := r.Context()
	u, ok := auth.UserFrom(ctx)
	if !ok {
		http.Redirect(w, r, LoginPath, http.StatusFound)
		return
	}
	data := teamPageData{indexPageData: defaultIndexPageData(h.devel)}
	applyUserToIndex(&data.indexPageData, u)
	if r.Method == http.MethodPost {
		m := course.TeamChange{Action: r.PostFormValue("action"), Name: r.PostFormValue("name")}
		for key, target := range map[string]*int64{"team_id": &m.TeamID, "student_id": &m.StudentID, "replacement_id": &m.ReplacementID, "set_id": &m.SetID, "resource_id": &m.ResourceID} {
			if raw := r.PostFormValue(key); raw != "" {
				id, err := strconv.ParseInt(raw, 10, 64)
				if err != nil || id <= 0 {
					writeError(w, 400, "invalid team or student number")
					return
				}
				*target = id
			}
		}
		var err error
		if r.PostForm.Has("username") {
			_, err = h.service.ChangeTeamByUsername(ctx, cid, m, r.PostFormValue("username"))
		} else {
			_, err = h.service.ChangeTeam(ctx, cid, m)
		}
		if err == nil {
			http.Redirect(w, r, fmt.Sprintf("/courses/%d/teams", cid), http.StatusSeeOther)
			return
		}
		if !teamConflict(err) && !errors.Is(err, course.ErrTeamInput) {
			handleCourseError(w, err)
			return
		}
		data.Error = err.Error()
	}
	var err error
	var roster []course.RosterEntry
	data.Teams, data.Names, roster, err = h.service.TeamPage(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	data.Course, err = h.service.GetCourse(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	data.AcademicID, err = h.service.MyAcademicID(ctx)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	for _, t := range data.Teams {
		if data.Student && slices.Contains(t.Members, data.AcademicID) {
			data.HasTeam = true
		}
	}
	if data.Staff {
		data.Unassigned = unassigned(roster, data.Teams)
	}
	data.Title = data.Course.Code + " · Teams"
	data.ContentTemplate = "teams_content"
	data.Open = data.Course.TeamsOpen(time.Now())
	renderTemplate(w, "layout", data)
}

func teamConflict(err error) bool {
	return errors.Is(err, course.ErrTeamUsername) || errors.Is(err, course.ErrTeamState) ||
		errors.Is(err, course.ErrTeamWithdrawal) || errors.Is(err, course.ErrFinalizedOnly) ||
		errors.Is(err, course.ErrTeamRange) ||
		errors.Is(err, course.ErrTeamResources) ||
		errors.Is(err, course.ErrTeamLocked) ||
		errors.Is(err, course.ErrTeamFull) ||
		errors.Is(err, course.ErrTeamTaken) ||
		errors.Is(err, course.ErrTeamName) || errors.Is(err, course.ErrInvited) || errors.Is(err, course.ErrNotEnrolled)
}

func unassigned(roster []course.RosterEntry, teams []course.Team) []course.RosterEntry {
	out := make([]course.RosterEntry, 0)
	assigned := map[int64]bool{}
	for _, t := range teams {
		if t.Status != course.Disbanded {
			for _, id := range t.Members {
				assigned[id] = true
			}
		}
	}
	for _, st := range roster {
		if !assigned[st.StudentID] {
			out = append(out, st)
		}
	}
	return out
}
