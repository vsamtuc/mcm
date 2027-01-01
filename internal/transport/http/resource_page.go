package http

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

type grantRow struct {
	resource.Grant
	Class, Owner, Team, SetName string
}

type grantColumn struct{ Key, Label string }
type resourcePageData struct {
	Columns    []grantColumn
	Owners     []resource.ResourceOwnerType
	Phases     []resource.Phase
	RefreshURL string
	indexPageData
	Course                      course.Course
	Sets                        []resource.TeamSet
	Students                    []course.RosterEntry
	StudentTeams                map[int64]string
	Rows                        []grantRow
	Filter                      url.Values
	Sort, Direction             string
	Total, Matched, First, Last int
	Prev, Next                  string
	Error, Notice, Username     string
	ReleasePlan                 resource.ReleasePlan
	Selected                    int64
}

func (p resourcePageData) SortURL(key string) string {
	dir := "asc"
	if key == p.Sort && p.Direction == "asc" {
		dir = "desc"
	}
	return p.link(key, dir, 1)
}
func (p resourcePageData) link(key, dir string, page int) string {
	q := url.Values{"sort": {key}, "dir": {dir}}
	for _, name := range []string{"q", "owner", "phase", "set"} {
		if value := p.Filter.Get(name); value != "" {
			q.Set(name, value)
		}
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	return "?" + q.Encode()
}

func (p *resourcePageData) filterRows(rows []grantRow) {
	q := p.Filter
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	p.Total = len(rows)
	for _, row := range rows {
		if v := q.Get("phase"); v != "" && v != string(row.Phase) {
			continue
		}
		if v := q.Get("owner"); v != "" && v != string(row.OwnerType) {
			continue
		}
		if v := q.Get("set"); v != "" && v != strconv.FormatInt(row.SetID, 10) {
			continue
		}
		if search != "" {
			text := fmt.Sprintf("#%d %s %s %s %s %s", row.ID, row.SetName, row.Class, row.Owner, row.Team, row.PublicName)
			if !strings.Contains(strings.ToLower(text), search) {
				continue
			}
		}
		p.Rows = append(p.Rows, row)
	}
	p.Sort = q.Get("sort")
	switch p.Sort {
	case "id", "set", "owner", "team", "phase", "created":
	default:
		p.Sort = "id"
	}
	p.Direction = "desc"
	if q.Get("dir") == "asc" {
		p.Direction = "asc"
	}
	slices.SortFunc(p.Rows, func(a, b grantRow) int {
		var order int
		switch p.Sort {
		case "set":
			order = cmp.Compare(a.SetID, b.SetID)
		case "owner":
			order = cmp.Compare(strings.ToLower(a.Owner), strings.ToLower(b.Owner))
		case "team":
			order = cmp.Compare(strings.ToLower(a.Team), strings.ToLower(b.Team))
		case "phase":
			order = cmp.Compare(a.Phase, b.Phase)
		case "created":
			order = a.CreatedAt.Compare(b.CreatedAt)
		}
		if order == 0 {
			order = cmp.Compare(a.ID, b.ID)
		}
		if p.Direction == "desc" {
			return -order
		}
		return order
	})
	const size = 25
	p.Matched = len(p.Rows)
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(1, min(page, (p.Matched+size-1)/size))
	p.RefreshURL = p.link(p.Sort, p.Direction, page)
	start := (page - 1) * size
	p.First = start + 1
	p.Last = min(start+size, p.Matched)
	p.Rows = p.Rows[start:p.Last]
	if page > 1 {
		p.Prev = p.link(p.Sort, p.Direction, page-1)
	}
	if p.Last < p.Matched {
		p.Next = p.link(p.Sort, p.Direction, page+1)
	}
}

// Require course management access before resolving names or handling a form.
func (h *coursePageHandler) resourcesPage(w http.ResponseWriter, r *http.Request, cid int64) {
	ctx := r.Context()
	u, ok := auth.UserFrom(ctx)
	if !ok {
		http.Redirect(w, r, LoginPath, 302)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	roster, err := h.service.CourseRoster(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	page := resourcePageData{indexPageData: defaultIndexPageData(h.devel), Filter: r.URL.Query(), Students: roster, StudentTeams: map[int64]string{}}
	applyUserToIndex(&page.indexPageData, u)
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if r.ParseForm() != nil {
			writeError(w, 400, "invalid resource form")
			return
		}
		action := r.PostForm.Get("action")
		id, e := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
		if action != "release-all" && (e != nil || id <= 0) {
			writeError(w, 400, "choose a resource or set")
			return
		}
		switch action {
		case "release-all":
			count, e := strconv.Atoi(r.PostForm.Get("count"))
			snapshot := r.PostForm.Get("snapshot")
			if e != nil || count <= 0 || snapshot == "" || r.PostForm.Get("confirm") != "release-all" {
				writeError(w, 400, "confirm release of all course grants")
				return
			}
			err = h.service.ReleaseAllGrants(ctx, cid, resource.ReleasePlan{Count: count, Snapshot: snapshot})
			if err == nil {
				http.Redirect(w, r, fmt.Sprintf("/courses/%d/resources?requested=release-all", cid), 303)
				return
			}
		case "acquire":
			page.Username = r.PostForm.Get("username")
			page.Selected = id
			var grant resource.Grant
			grant, err = h.service.AcquireGrantForStudent(ctx, cid, id, page.Username)
			id = grant.ID
		case "release", "cascade":
			err = h.service.ReleaseGrant(ctx, cid, id, action == "cascade")
		default:
			writeError(w, 400, "unknown action")
			return
		}
		if err == nil {
			q := page.Filter
			q.Set("requested", action)
			q.Set("grant", strconv.FormatInt(id, 10))
			http.Redirect(w, r, fmt.Sprintf("/courses/%d/resources?%s", cid, q.Encode()), 303)
			return
		}
		if !teamConflict(err) && !errors.Is(err, resource.ErrNotFound) {
			handleCourseError(w, err)
			return
		}
		page.Error = err.Error()
	} else if page.Filter.Get("requested") == "release-all" {
		page.Notice = "Release requested for all confirmed course grants."
	} else if id, e := strconv.ParseInt(page.Filter.Get("grant"), 10, 64); e == nil && id > 0 {
		switch page.Filter.Get("requested") {
		case "acquire":
			page.Notice = fmt.Sprintf("Acquisition requested for resource #%d.", id)
		case "release", "cascade":
			page.Notice = fmt.Sprintf("Release requested for resource #%d.", id)
		}
	}
	page.Course, err = h.service.GetCourse(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	page.Title = page.Course.Code + " · Resources"
	page.ContentTemplate = "resources_content"
	page.Columns = []grantColumn{{"id", "ID"}, {"set", "Set"}, {"owner", "Owner"}, {"team", "Team"}, {"phase", "Phase"}, {"created", "Created"}}
	page.Owners = []resource.ResourceOwnerType{resource.OwnerTypeStudent, resource.OwnerTypeTeam, resource.OwnerTypeStudentInTeam}
	page.Phases = []resource.Phase{resource.Pending, resource.Applying, resource.Active, resource.Deleting, resource.Failed}
	page.Sets, err = h.teamSets(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	teams, err := h.service.ListTeams(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}
	grants, err := h.service.Grants(ctx, cid)
	if err != nil {
		handleCourseError(w, err)
		return
	}

	page.ReleasePlan = resource.PlanRelease(cid, grants)
	slices.SortFunc(page.Sets, func(a, b resource.TeamSet) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(roster, func(a, b course.RosterEntry) int { return cmp.Compare(a.Username, b.Username) })
	students := course.Usernames{}
	for _, s := range roster {
		students[s.StudentID] = s.Username
	}
	teamNames := map[int64]string{}
	for _, t := range teams {
		teamNames[t.ID] = t.Name
		if t.Status == course.Finalized {
			for _, sid := range t.Members {
				page.StudentTeams[sid] = t.Name
			}
		}
	}
	sets := map[int64]resource.TeamSet{}
	for _, set := range page.Sets {
		sets[set.ID] = set
	}
	rows := make([]grantRow, 0, len(grants))
	for _, g := range grants {
		set := sets[g.SetID]
		row := grantRow{Grant: g, SetName: set.SetName, Class: set.Name + " " + set.Version}
		if g.OwnerType == resource.OwnerTypeTeam {
			row.TeamID = g.OwnerID
		}
		if row.TeamID != 0 {
			row.Team = teamNames[row.TeamID]
			if row.Team == "" {
				row.Team = fmt.Sprintf("Team #%d", row.TeamID)
			}
		}
		if g.OwnerType == resource.OwnerTypeTeam {
			row.Owner = row.Team
		} else {
			row.Owner = students[g.OwnerID]
			if row.Owner == "" {
				row.Owner = fmt.Sprintf("Student #%d", g.OwnerID)
			}
		}
		rows = append(rows, row)
	}
	page.filterRows(rows)
	renderTemplate(w, "layout", page)
}
