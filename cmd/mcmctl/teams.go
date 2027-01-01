package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/vsamtuc/mcm/pkg/course"
)

func (c *cli) teams(args []string) error {
	usage := errors.New("invalid team arguments, see mcmctl help")
	if len(args) < 2 || !number(args[1]) {
		return usage
	}
	path := "/api/courses/" + args[1] + "/teams"
	m := course.TeamChange{Action: args[0]}
	if m.Action == "list" && len(args) == 2 {
		return c.request("GET", path, nil, &[]course.Team{})
	}
	if m.Action == "get" && len(args) == 3 && number(args[2]) || m.Action == "list" && len(args) == 4 && args[2] == "--status" {
		var teams []course.Team
		if err := c.do("GET", path, nil, &teams); err != nil {
			return err
		}
		if m.Action == "get" {
			id, _ := strconv.ParseInt(args[2], 10, 64)
			for _, t := range teams {
				if t.ID == id {
					return c.print(&t)
				}
			}
			return course.ErrTeamMissing
		}
		switch args[3] {
		case course.Forming, course.Pending, course.Finalized, course.Disbanded:
		default:
			return usage
		}
		filtered := make([]course.Team, 0)
		for _, t := range teams {
			if t.Status == args[3] {
				filtered = append(filtered, t)
			}
		}
		return c.print(&filtered)
	}
	if m.Action == "create" && len(args) == 3 {
		m.Name = args[2]
	} else {
		if len(args) < 3 || !number(args[2]) {
			return usage
		}
		m.TeamID, _ = strconv.ParseInt(args[2], 10, 64)
		switch m.Action {
		case "leave", "accept", "decline", "ready", "unready", "approve", "reject", "finalize":
			if len(args) != 3 {
				return usage
			}
		case "rename":
			if len(args) != 4 {
				return usage
			}
			m.Name = args[3]
		case "invite", "cancel", "add", "remove":
			if len(args) != 4 || !number(args[3]) {
				return usage
			}
			m.StudentID, _ = strconv.ParseInt(args[3], 10, 64)
		case "replace":
			if len(args) != 5 || !number(args[3]) || !number(args[4]) {
				return usage
			}
			m.StudentID, _ = strconv.ParseInt(args[3], 10, 64)
			m.ReplacementID, _ = strconv.ParseInt(args[4], 10, 64)
		case "acquire":
			if len(args) != 4 || !number(args[3]) {
				return usage
			}
			m.SetID, _ = strconv.ParseInt(args[3], 10, 64)
		case "release":
			if len(args) < 4 || !number(args[3]) || !confirmed(args[4:]) {
				return errors.New("use team release COURSE TEAM RESOURCE --yes")
			}
			m.Cascade = len(args) == 6
			m.ResourceID, _ = strconv.ParseInt(args[3], 10, 64)
		case "disband":
			if len(args) != 4 || args[3] != "--yes" {
				return errors.New("append --yes to disband the team")
			}
		default:
			return usage
		}
	}
	return c.request("POST", path, m, &course.Team{})
}

func printTeams(w io.Writer, teams []course.Team) {
	fmt.Fprintln(w, "TEAM ID\tCOURSE\tNAME\tSTATUS\tREADY IDs\tMEMBER IDs\tINVITED IDs")
	for _, t := range teams {
		fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%v\t%v\t%v\n", t.ID, t.CourseID, clean(t.Name), t.Status, t.Ready, t.Members, t.Invitations)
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
