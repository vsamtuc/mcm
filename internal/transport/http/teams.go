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
	"github.com/vsamtuc/mcm/pkg/resource"
)

func registerTeamRoutes(mux *http.ServeMux, h *coursePageHandler) {
	mux.HandleFunc("GET /api/courses/{id}/teams/invitations", withCourseID(h.teamInvitations))
	mux.HandleFunc("GET /api/courses/{id}/teams", withCourseID(func(w http.ResponseWriter, r *http.Request, id int64) {
		teams, err := h.service.ListTeams(r.Context(), id)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, teams)
	}))
	mux.HandleFunc("POST /api/courses/{id}/teams", withCourseID(func(w http.ResponseWriter, r *http.Request, id int64) {
		var change course.TeamChangeRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		dec.DisallowUnknownFields()
		if dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, 400, "invalid team change")
			return
		}
		var team course.Team
		var err error
		if change.Username != "" {
			if (change.Action != "invite" && change.Action != "cancel") || change.StudentID != 0 {
				writeError(w, 400, "use username instead of student_id for invite or cancel")
				return
			}
			team, err = h.service.ChangeTeamByUsername(r.Context(), id, change.TeamChange, change.Username)
		} else {
			team, err = h.service.ChangeTeam(r.Context(), id, change.TeamChange)
		}
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, team)
	}))
	mux.HandleFunc("GET /courses/{id}/teams", withCourseID(h.teamPage))
	mux.HandleFunc("POST /courses/{id}/teams", withCourseID(h.teamPage))
}

func (h *coursePageHandler) teamInvitations(w http.ResponseWriter, r *http.Request, cid int64) {
	q := r.URL.Query()
	direction := q.Get("direction")
	if direction != "incoming" && direction != "outgoing" {
		writeError(w, 400, "expected incoming or outgoing direction")
		return
	}
	var tid int64
	if q.Has("team_id") {
		var err error
		tid, err = strconv.ParseInt(q.Get("team_id"), 10, 64)
		if direction != "outgoing" || err != nil || tid <= 0 {
			writeError(w, 400, "expected a positive team ID for outgoing invitations only")
			return
		}
	}
	invitations, err := h.service.ListTeamInvitations(r.Context(), cid, tid, direction == "incoming")
	if err != nil {
		handleCourseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invitations)
}

type personalSet struct {
	resource.TeamSet
	Grants    []resource.Grant
	Missing   []int64
	NeedsTeam bool
}
type teamPageData struct {
	Personal []personalSet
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
		var err error
		m := course.TeamChange{Cascade: r.PostFormValue("cascade") == "yes", Action: r.PostFormValue("action"), Name: r.PostFormValue("name")}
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
		if m.Action == "update" {
			for key, field := range map[string]*course.SizeChange{"min_team_size": &m.MinTeamSize, "max_team_size": &m.MaxTeamSize} {
				if !r.PostForm.Has(key) {
					continue
				}
				field.Set = true
				if raw := r.PostFormValue(key); raw != "" {
					n, err := strconv.Atoi(raw)
					if err != nil {
						writeError(w, 400, "invalid team size")
						return
					}
					field.Value = &n
				}
			}
		}
		if r.PostForm.Has("username") {
			_, err = h.service.ChangeTeamByUsername(ctx, cid, m, r.PostFormValue("username"))
		} else {
			_, err = h.service.ChangeTeam(ctx, cid, m)
		}
		if err == nil {
			http.Redirect(w, r, fmt.Sprintf("/courses/%d/teams", cid), http.StatusSeeOther)
			return
		}
		if !teamConflict(err) && !errors.Is(err, course.ErrTeamSize) && !errors.Is(err, course.ErrTeamInput) && !errors.Is(err, course.ErrInvalidTeamName) {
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
	sets, err := h.teamSets(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	if slices.ContainsFunc(sets, func(s resource.TeamSet) bool { return s.OwnerType != resource.OwnerTypeTeam }) {
		grants, err := h.service.Grants(ctx, cid)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		active := map[int64]bool{}
		for _, g := range grants {
			if g.Phase == resource.Active {
				active[g.SetID] = true
			}
		}
		finalized := slices.ContainsFunc(data.Teams, func(t course.Team) bool {
			return t.Status == course.Finalized && slices.Contains(t.Members, data.AcademicID)
		})
		for _, set := range sets {
			if set.OwnerType == resource.OwnerTypeTeam {
				continue
			}
			row := personalSet{TeamSet: set, NeedsTeam: set.OwnerType == resource.OwnerTypeStudentInTeam && !finalized}
			for _, g := range grants {
				if g.SetID == set.ID {
					row.Grants = append(row.Grants, g)
				}
			}
			for _, target := range set.Dependencies {
				if !active[target] {
					row.Missing = append(row.Missing, target)
				}
			}
			data.Personal = append(data.Personal, row)
		}
	}
	data.Title = data.Course.Code + " · Teams"
	data.ContentTemplate = "teams_content"
	data.Open = data.Course.TeamsOpen(time.Now())
	renderTemplate(w, "layout", data)
}

func teamConflict(err error) bool {
	return errors.Is(err, resource.ErrGrantsChanged) || errors.Is(err, resource.ErrPrerequisite) || errors.Is(err, resource.ErrAmbiguous) || errors.Is(err, resource.ErrDependents) || errors.Is(err, resource.ErrDependentSets) ||
		errors.Is(err, resource.ErrCourseInactive) || errors.Is(err, resource.ErrExpired) || errors.Is(err, resource.ErrSetDeleting) || errors.Is(err, resource.ErrSetChanged) || errors.Is(err, resource.ErrLimit) || errors.Is(err, resource.ErrUnavailable) || errors.Is(err, resource.ErrRelease) || errors.Is(err, resource.ErrProvision) || errors.Is(err, course.ErrTeamUsername) || errors.Is(err, course.ErrTeamState) ||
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
