package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
)

// A student may see both a membership and invitations. Never choose by
// list position, and never interpret a professor ID as a student ID.
func (c *cli) studentTeam(path, action, name string) (course.Team, error) {
	var me application.Dashboard
	if err := c.do("GET", "/api/me", nil, &me); err != nil {
		return course.Team{}, err
	}
	user := auth.User{Roles: me.Roles}
	if !user.IsStudent() || me.AcademicID <= 0 {
		return course.Team{}, errors.New("specify a team name or ID, only students can omit it")
	}
	var teams []course.Team
	if err := c.do("GET", path, nil, &teams); err != nil {
		return course.Team{}, err
	}
	invitation := action == "accept" || action == "decline"
	var match course.Team
	for _, t := range teams {
		ids := t.Members
		if invitation {
			if name != "" && !strings.EqualFold(name, t.Name) {
				continue
			}
			ids = t.Invitations
		}
		if t.Status == course.Disbanded || !slices.Contains(ids, me.AcademicID) {
			continue
		}
		if match.ID != 0 {
			if invitation {
				return course.Team{}, errors.New("multiple teams match, use team invitations mine and specify the team name or ID")
			}
			return course.Team{}, errors.New("multiple teams match, use team list and specify a team name or ID")
		}
		match = t
	}
	if match.ID == 0 {
		if invitation {
			if name != "" {
				return match, fmt.Errorf("no pending invitation from team %q in this course", name)
			}
			return match, errors.New("no pending invitation in this course")
		}
		return match, errors.New("you are not a member of a team in this course")
	}
	return match, nil
}

// Team names can be reused after disbandment. Prefer the current team,
// and require an ID if only ambiguous historical matches remain.
func (c *cli) lookupTeam(path, ref string) (course.Team, error) {
	var teams []course.Team
	if err := c.do("GET", path, nil, &teams); err != nil {
		return course.Team{}, err
	}
	var matches []course.Team
	for _, t := range teams {
		if number(ref) {
			if strconv.FormatInt(t.ID, 10) == ref {
				return t, nil
			}
		} else if strings.EqualFold(t.Name, ref) {
			matches = append(matches, t)
		}
	}
	if len(matches) == 0 {
		return course.Team{}, course.ErrTeamMissing
	}
	if len(matches) > 1 {
		matches = slices.DeleteFunc(matches, func(t course.Team) bool { return t.Status == course.Disbanded })
		if len(matches) != 1 {
			return course.Team{}, errors.New("ambiguous team name, specify a team ID")
		}
	}
	return matches[0], nil
}

func (c *cli) teamID(path, ref string) (int64, error) {
	if number(ref) {
		return strconv.ParseInt(ref, 10, 64)
	}
	team, err := c.lookupTeam(path, ref)
	return team.ID, err
}

func studentUsername(ref string) (string, error) {
	username := strings.TrimSpace(strings.TrimPrefix(ref, "@"))
	if username == "" {
		return "", errors.New("expected a student username or ID")
	}
	return username, nil
}

// Only course managers have roster access. Invitations use the server's
// restricted lookup so students never need to download the roster.
func (c *cli) memberIDs(coursePath string, refs []string) ([]int64, error) {
	var names course.Usernames
	ids := make([]int64, len(refs))
	for i, ref := range refs {
		if number(ref) {
			ids[i], _ = strconv.ParseInt(ref, 10, 64)
			continue
		}
		username, err := studentUsername(ref)
		if err != nil {
			return nil, err
		}
		if names == nil {
			var roster []course.RosterEntry
			if err := c.do("GET", coursePath+"/students", nil, &roster); err != nil {
				return nil, err
			}
			names = course.Usernames{}
			for _, student := range roster {
				names[student.StudentID] = student.Username
			}
		}
		ids[i] = names.Resolve(username)
		if ids[i] == 0 {
			return nil, fmt.Errorf("student %q: %w", username, course.ErrTeamUsername)
		}
	}
	return ids, nil
}

func parseTeamSizes(args []string, m *course.TeamChange) error {
	if len(args) == 0 {
		return errors.New("provide a size or clear an override")
	}
	for len(args) > 0 {
		option := args[0]
		args = args[1:]
		var field *course.SizeChange
		switch option {
		case "--min-size", "--clear-min-size":
			field = &m.MinTeamSize
		case "--max-size", "--clear-max-size":
			field = &m.MaxTeamSize
		default:
			return fmt.Errorf("unknown team update option %q", option)
		}
		if field.Set {
			return errors.New("specify each team size only once")
		}
		field.Set = true
		if strings.HasPrefix(option, "--clear-") {
			continue
		}
		if len(args) == 0 || !number(args[0]) {
			return fmt.Errorf("%s requires a positive integer", option)
		}
		n, err := strconv.Atoi(args[0])
		if err != nil {
			return err
		}
		field.Value = &n
		args = args[1:]
	}
	return nil
}

func (c *cli) teams(args []string) error {
	usage := errors.New("invalid team arguments, see mcmctl help team")
	if len(args) == 0 {
		return usage
	}
	id, err := c.courseID()
	if err != nil {
		return err
	}
	coursePath := "/api/courses/" + id
	path := coursePath + "/teams"
	m := course.TeamChange{Action: args[0]}
	args = args[1:]
	switch m.Action {
	case "update":
		if len(args) < 2 {
			return usage
		}
		if err := parseTeamSizes(args[1:], &m); err != nil {
			return err
		}
		m.TeamID, err = c.teamID(path, args[0])
		if err != nil {
			return err
		}
		return c.request("POST", path, m, &course.Team{})
	case "invitations":
		endpoint := path + "/invitations?direction="
		switch {
		case len(args) == 1 && args[0] == "mine":
			endpoint += "incoming"
		case len(args) == 1 && args[0] == "list":
			endpoint += "outgoing"
		case len(args) == 2 && args[0] == "list":
			tid, err := c.teamID(path, args[1])
			if err != nil {
				return err
			}
			endpoint += "outgoing&team_id=" + strconv.FormatInt(tid, 10)
		default:
			return errors.New("use team invitations list [TEAM] or team invitations mine")
		}
		return c.request("GET", endpoint, nil, &[]course.TeamInvitation{})
	case "list":
		if len(args) == 0 {
			return c.request("GET", path, nil, &[]course.Team{})
		}
		if len(args) != 2 || args[0] != "--status" {
			return usage
		}
		switch args[1] {
		case course.Forming, course.Pending, course.Finalized, course.Disbanded:
		default:
			return usage
		}
		var teams []course.Team
		if err := c.do("GET", path, nil, &teams); err != nil {
			return err
		}
		filtered := make([]course.Team, 0)
		for _, t := range teams {
			if t.Status == args[1] {
				filtered = append(filtered, t)
			}
		}
		return c.print(&filtered)
	case "create":
		if len(args) != 1 {
			return usage
		}
		m.Name = args[0]
		return c.request("POST", path, m, &course.Team{})
	case "release", "disband":
		i := slices.IndexFunc(args, func(v string) bool { return v == "--yes" || v == "--cascade" })
		if i < 0 || !confirmed(args[i:]) || m.Action == "disband" && len(args[i:]) != 1 {
			return fmt.Errorf("append --yes to confirm team %s", m.Action)
		}
		m.Cascade = len(args[i:]) == 2
		args = args[:i]
	}
	// Count the operands after TEAM to distinguish an omitted team from
	// a student, resource or set identifier.
	var invitationName string
	optional := false
	operands := 0
	switch m.Action {
	case "accept", "decline":
		optional = true
		if len(args) == 1 && !number(args[0]) {
			invitationName = strings.TrimSpace(args[0])
			if invitationName == "" {
				return usage
			}
			args = args[1:]
		}
	case "get", "leave", "ready", "unready":
		optional = true
	case "invite", "cancel", "acquire", "release":
		optional = true
		operands = 1
	case "rename", "add", "remove":
		operands = 1
	case "replace":
		operands = 2
	case "approve", "reject", "finalize", "disband":
	default:
		return usage
	}
	if optional && len(args) == operands {
		team, err := c.studentTeam(path, m.Action, invitationName)
		if err != nil {
			return err
		}
		if m.Action == "get" {
			return c.print(&team)
		}
		m.TeamID = team.ID
	} else {
		if len(args) != operands+1 {
			return usage
		}
		if m.Action == "get" {
			team, err := c.lookupTeam(path, args[0])
			if err != nil {
				return err
			}
			return c.print(&team)
		}
		m.TeamID, err = c.teamID(path, args[0])
		if err != nil {
			return err
		}
		args = args[1:]
	}
	switch m.Action {
	case "rename":
		m.Name = args[0]
	case "invite", "cancel":
		if !number(args[0]) {
			username, err := studentUsername(args[0])
			if err != nil {
				return err
			}
			request := course.TeamChangeRequest{TeamChange: m, Username: username}
			return c.request("POST", path, request, &course.Team{})
		}
		m.StudentID, _ = strconv.ParseInt(args[0], 10, 64)
	case "add", "remove", "replace":
		ids, err := c.memberIDs(coursePath, args)
		if err != nil {
			return err
		}
		m.StudentID = ids[0]
		if m.Action == "replace" {
			m.ReplacementID = ids[1]
		}
	case "acquire", "release":
		if !number(args[0]) {
			return usage
		}
		resourceID, _ := strconv.ParseInt(args[0], 10, 64)
		if m.Action == "acquire" {
			m.SetID = resourceID
		} else {
			m.ResourceID = resourceID
		}
	}
	return c.request("POST", path, m, &course.Team{})
}

func printTeams(w io.Writer, selected course.Course, teams []course.Team) {
	limit := func(n int, override *int) string {
		if override == nil {
			return fmt.Sprintf("%d (course)", n)
		}
		return strconv.Itoa(n)
	}
	fmt.Fprintln(w, "TEAM ID\tCOURSE\tNAME\tSTATUS\tMIN\tMAX\tREADY IDs\tMEMBER IDs\tINVITED IDs")
	for _, t := range teams {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%v\t%v\t%v\n",
			t.ID, selected.Code, clean(t.Name), t.Status,
			limit(t.Minimum(selected), t.MinTeamSize), limit(t.Maximum(selected), t.MaxTeamSize),
			t.Ready, t.Members, t.Invitations)
		for _, rs := range t.Resources {
			fmt.Fprintf(w, "  Set %d · %s · %s · %d/%d allocated\n",
				rs.SetID, clean(rs.SetName), clean(rs.Name), len(rs.IDs), rs.Limit)
			if rs.Deleting {
				fmt.Fprintln(w, "    Removal in progress")
			}
			for _, id := range rs.IDs {
				fmt.Fprintf(w, "    Resource %d · %s\t%s\n", id, clean(rs.Phases[id]), clean(rs.PublicNames[id]))
			}
		}
	}
}
