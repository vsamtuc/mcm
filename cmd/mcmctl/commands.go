package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/naming"
	"github.com/vsamtuc/mcm/pkg/resource"
)

type resourceSetID struct {
	Name string `json:"name"`
	ID   int64  `json:"id"`
}

func number(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

func (c *cli) requireCourse() error {
	if !naming.ValidCourseCode(c.courseCode) {
		return errors.New("select a course code with --course CODE, MCM_COURSE or config set-course CODE")
	}
	return nil
}

// Resolve against the full catalog, including courses a student can still join.
// Never cache an ID across invocations because codes can be reassigned.
func (c *cli) courseID() (string, error) {
	if err := c.requireCourse(); err != nil {
		return "", err
	}
	var catalog []course.Course
	if err := c.do("GET", "/api/courses", nil, &catalog); err != nil {
		return "", err
	}
	for _, item := range catalog {
		if item.Code == c.courseCode && item.ID > 0 {
			c.selectedCourse = item
			return strconv.FormatInt(item.ID, 10), nil
		}
	}
	return "", fmt.Errorf("unknown course %q, check mcmctl course list", c.courseCode)
}

func (c *cli) command(a []string) error {
	if len(a) == 2 && a[0] == "import" {
		return c.importManifest(a[1])
	}
	if len(a) == 3 && a[0] == "provisioner" && a[1] == "export" {
		return c.exportManifest(a[0], a[2])
	}
	switch a[0] {
	case "provisioner":
		return c.provisioners(a[1:])
	case "resource":
		if len(a) == 2 && a[1] == "classes" {
			return c.request("GET", "/api/resource-classes", nil, &[]resource.ResourceClass{})
		}
		if len(a) == 4 && a[1] == "schema" && number(a[2]) {
			switch a[3] {
			case "set", "resource", "status", "secrets":
			default:
				return errors.New("expected set, resource, status or secrets")
			}
			var doc json.RawMessage
			if err := c.do("GET", "/api/resource-classes/"+a[2]+"/schemas/"+a[3], nil, &doc); err != nil {
				return err
			}
			enc := json.NewEncoder(c.out)
			if !c.json {
				enc.SetIndent("", "  ")
			}
			return enc.Encode(doc)
		}
		if len(a) < 2 || a[1] == "schema" || a[1] == "classes" {
			break
		}
		id, err := c.courseID()
		if err != nil {
			return err
		}
		if a[1] == "provisioners" && len(a) == 3 && number(a[2]) {
			return c.request("GET", "/api/courses/"+id+"/provisioners?class_id="+a[2], nil, &[]resource.ProvisionerInfo{})
		}
		path := "/api/courses/" + id + "/team-sets"
		grants := "/api/courses/" + id + "/grants"
		if a[1] == "grants" && len(a) == 2 {
			return c.request("GET", grants, nil, &[]resource.Grant{})
		}
		if (a[1] == "secrets" || a[1] == "kubeconfig") && len(a) == 3 && number(a[2]) {
			var secret json.RawMessage
			if err := c.do("POST", grants+"/"+a[2]+"/secrets", nil, &secret); err != nil {
				return err
			}
			if a[1] == "kubeconfig" {
				var credentials struct{ Kubeconfig json.RawMessage }
				if json.Unmarshal(secret, &credentials) != nil || len(credentials.Kubeconfig) == 0 {
					return errors.New("grant has no kubeconfig")
				}
				secret = credentials.Kubeconfig
			}
			return json.NewEncoder(c.out).Encode(secret)
		}
		if a[1] == "acquire" && len(a) >= 3 && number(a[2]) {
			var input any
			if len(a) != 3 {
				if len(a) != 5 || a[3] != "--for" || strings.TrimSpace(a[4]) == "" {
					return errors.New("use resource acquire SET [--for USERNAME]")
				}
				input = map[string]string{"username": a[4]}
			}
			return c.request("POST", path+"/"+a[2]+"/acquire", input, &resource.Grant{})
		}
		if a[1] == "release-all" {
			if len(a) != 2 && (len(a) != 3 || a[2] != "--yes") {
				return errors.New("use resource release-all [--yes]")
			}
			endpoint := grants + "/release-all"
			var plan resource.ReleasePlan
			if err := c.do("GET", endpoint, nil, &plan); err != nil {
				return err
			}
			if len(a) == 2 {
				if c.json {
					return json.NewEncoder(c.out).Encode(plan)
				}
				_, err := fmt.Fprintf(c.out, "Course %s · Grants to release across all students and teams · %d. Resource sets will remain. Use --yes to release all current grants.\n", c.courseCode, plan.Count)
				return err
			}
			return c.request("POST", endpoint, map[string]any{"confirm": true, "count": plan.Count, "snapshot": plan.Snapshot}, nil)
		}
		if a[1] == "remove-set" || a[1] == "release" {
			if len(a) < 3 || !number(a[2]) || !confirmed(a[3:]) {
				return fmt.Errorf("use resource %s ID [--cascade] --yes", a[1])
			}
			if a[1] == "release" {
				path = grants
			}
			path += "/" + a[2]
			if len(a) == 5 {
				path += "?cascade=true"
			}
			return c.request("DELETE", path, nil, nil)
		}
		if a[1] == "sets" && len(a) == 2 {
			return c.request("GET", path, nil, &[]resource.TeamSet{})
		}
		if a[1] == "rename-set" && len(a) == 4 && number(a[2]) {
			return c.request("PUT", path+"/"+a[2]+"/name", map[string]string{"name": a[3]}, nil)
		}
		if a[1] == "create-set" && len(a) >= 3 && number(a[2]) {
			class, _ := strconv.ParseInt(a[2], 10, 64)
			body := map[string]any{"class_id": class}
			deps := resource.Bindings{}
			for args := a[3:]; len(args) > 0; args = args[2:] {
				if len(args) < 2 {
					return errors.New("expected value for option")
				}
				switch args[0] {
				case "--name":
					body["name"] = args[1]
				case "--owner":
					switch args[1] {
					case "student", "Student":
						body["owner_type"] = resource.OwnerTypeStudent
					case "team", "Team":
						body["owner_type"] = resource.OwnerTypeTeam
					case "student-in-team", "StudentInTeam":
						body["owner_type"] = resource.OwnerTypeStudentInTeam
					default:
						return errors.New("expected team, student or student-in-team")
					}
				case "--expires-at":
					end, err := time.Parse(time.RFC3339, args[1])
					if err != nil {
						return errors.New("expected --expires-at RFC3339")
					}
					body["expires_at"] = end.UTC()
				case "--depends":
					name, id, ok := strings.Cut(args[1], "=")
					if !ok || name == "" || !number(id) || deps[name] != 0 {
						return errors.New("expected --depends NAME=SET with a unique name")
					}
					deps[name], _ = strconv.ParseInt(id, 10, 64)
					body["dependencies"] = deps
				case "--limit":
					if !number(args[1]) {
						return errors.New("use --limit with a positive integer")
					}
					body["limit"], _ = strconv.ParseInt(args[1], 10, 64)
				case "--spec":
					raw, err := readSpec(args[1])
					if err != nil {
						return err
					}
					body["spec"] = raw
				case "--provisioner":
					if args[1] != "0" && !number(args[1]) {
						return errors.New("expected nonnegative provisioner ID")
					}
					body["provisioner_id"], _ = strconv.ParseInt(args[1], 10, 64)
				default:
					return errors.New("expected --name, --expires-at, --owner, --depends, --limit, --spec or --provisioner")
				}
			}
			return c.request("POST", path, body, &resourceSetID{})
		}
	case "team":
		return c.teams(a[1:])
	case "dashboard":
		if len(a) == 1 {
			return c.request("GET", "/api/me", nil, &application.Dashboard{})
		}
	case "course":
		return c.courses(a[1:])
	case "enroll", "withdraw":
		id, err := c.courseID()
		if err != nil {
			return err
		}
		path := "/api/me/courses/" + id
		if a[0] == "enroll" {
			return c.enroll(path, a[1:])
		}
		if len(a) == 1 {
			return c.request("DELETE", path, nil, nil)
		}
	case "roster", "instructor":
		if len(a) < 2 {
			break
		}
		id, err := c.courseID()
		if err != nil {
			return err
		}
		path := "/api/courses/" + id
		if a[0] == "roster" {
			path += "/students"
			if a[1] == "list" && len(a) == 3 && a[2] == "--unassigned" {
				return c.request("GET", path+"?unassigned=true", nil, &[]course.RosterEntry{})
			}
			if a[1] == "list" && len(a) == 2 {
				return c.request("GET", path, nil, &[]course.RosterEntry{})
			}
			if len(a) == 3 && (a[1] == "add" || a[1] == "remove") {
				ref := a[2]
				if !number(ref) {
					username, err := studentUsername(ref)
					if err != nil {
						return err
					}
					ref = "@" + url.PathEscape(username)
				}
				method := "PUT"
				if a[1] == "remove" {
					method = "DELETE"
				}
				return c.request(method, path+"/"+ref, nil, nil)
			}
			break
		}
		path += "/instructors"
		if len(a) < 3 || !number(a[2]) {
			break
		}
		if a[1] == "remove" && len(a) == 3 {
			return c.request("DELETE", path+"/"+a[2], nil, &course.Course{})
		}
		if a[1] == "add" && len(a) <= 4 {
			role := "primary"
			if len(a) == 4 {
				role = a[3]
			}
			if role != "primary" && role != "assistant" {
				return errors.New("expected primary or assistant")
			}
			id, _ := strconv.ParseInt(a[2], 10, 64)
			return c.request("POST", path, course.Instructor{ProfessorID: id, Role: role}, &course.Course{})
		}
	case "user":
		if len(a) == 3 && a[1] == "get" {
			return c.request("GET", "/api/users?username="+url.QueryEscape(a[2]), nil, &application.DirectoryUser{})
		}
		if len(a) != 4 || !application.IsMCMRole(a[3]) {
			break
		}
		id, err := uuid.Parse(a[2])
		if err != nil || id.String() != a[2] || id == uuid.Nil {
			return errors.New("use the UUID shown by user get")
		}
		path := "/api/users/" + id.String() + "/roles/" + a[3]
		if a[1] == "grant" {
			return c.request("PUT", path, nil, nil)
		}
		if a[1] == "revoke" && a[3] != "student" {
			return c.request("DELETE", path, nil, nil)
		}
	}
	return errors.New("invalid arguments, see mcmctl help")
}

func (c *cli) courses(a []string) error {
	const root = "/api/courses"
	if len(a) == 1 {
		if a[0] == "mine" {
			var dashboard application.Dashboard
			if err := c.do("GET", "/api/me", nil, &dashboard); err != nil {
				return err
			}
			return c.print(&dashboard.Courses)
		}
		paths := map[string]string{"list": root, "available": "/api/me/available-courses"}
		if p := paths[a[0]]; p != "" {
			return c.request("GET", p, nil, &[]course.Course{})
		}
	}
	if len(a) > 0 && a[0] == "create" {
		return c.courseFields("POST", root, a[1:])
	}
	if len(a) == 0 {
		return errors.New("expected course command, see mcmctl help course")
	}
	if a[0] == "export" && len(a) == 1 {
		if err := c.requireCourse(); err != nil {
			return err
		}
		return c.exportManifest("course", c.courseCode)
	}
	id, err := c.courseID()
	if err != nil {
		return err
	}
	path := root + "/" + id
	switch a[0] {
	case "password":
		return c.changePassword(path, a[1:])
	case "delete":
		if len(a) != 2 || a[1] != "--yes" {
			return errors.New("course deletion removes enrollments and teams, append --yes to confirm")
		}
		return c.request("DELETE", path, nil, nil)
	case "update":
		return c.courseFields("PUT", path, a[1:])
	case "get", "activate", "deactivate":
		if len(a) != 1 {
			break
		}
		if a[0] == "get" {
			return c.request("GET", path, nil, &course.Course{})
		}
		return c.request("PUT", path, map[string]bool{"active": a[0] == "activate"}, &course.Course{})
	}
	return errors.New("invalid course arguments, see mcmctl help course")
}

func (c *cli) courseFields(method, path string, args []string) error {
	f := flag.NewFlagSet("course", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	for _, key := range []string{"code", "title", "term", "deadline"} {
		f.String(key, "", key)
	}
	var prompt, stdin bool
	if method == "POST" {
		f.BoolVar(&prompt, "password", false, "prompt for enrollment password")
		f.BoolVar(&stdin, "password-stdin", false, "read enrollment password from standard input")
	}
	minimum := f.Int("min-team-size", 0, "Minimum students per team")
	policy := f.String("team-policy", "", "student, approval or instructor")
	size := f.Int("max-team-size", 0, "Maximum students per team")
	lock := f.String("team-lock", "", "RFC3339 team lock date or none")
	if err := f.Parse(args); err != nil {
		return err
	}
	fields := map[string]any{}
	f.Visit(func(v *flag.Flag) { fields[v.Name] = strings.TrimSpace(v.Value.String()) })
	if f.NArg() != 0 || len(fields) == 0 {
		return errors.New("expected course fields, see mcmctl help course")
	}
	for _, key := range []string{"code", "title", "term", "deadline"} {
		if v, ok := fields[key]; (method == "POST" || ok) && (!ok || v == "") {
			return fmt.Errorf("--%s is required", key)
		}
	}
	if _, ok := fields["team-policy"]; ok {
		if *policy == "" {
			return course.ErrPolicy
		}
		delete(fields, "team-policy")
		fields["team_formation_policy"] = *policy
	}
	if _, ok := fields["min-team-size"]; ok {
		if *minimum < 1 {
			return course.ErrTeamSize
		}
		delete(fields, "min-team-size")
		fields["min_team_size"] = *minimum
	}
	if _, ok := fields["max-team-size"]; ok {
		if *size < 1 {
			return course.ErrTeamSize
		}
		delete(fields, "max-team-size")
		fields["max_team_size"] = *size
	}
	if _, ok := fields["team-lock"]; ok {
		delete(fields, "team-lock")
		if *lock == "none" && method == "PUT" {
			fields["clear_team_lock"] = true
		} else {
			date, err := time.Parse(time.RFC3339, *lock)
			if err != nil {
				return errors.New("use RFC3339 for --team-lock, or none when updating")
			}
			fields["team_lock_date"] = date
		}
	}
	if raw, ok := fields["deadline"].(string); ok {
		if _, err := time.Parse(time.RFC3339, raw); err != nil {
			return errors.New("use an RFC3339 deadline with time zone, e.g. 2030-10-10T12:00:00Z")
		}
		delete(fields, "deadline")
		fields["add_drop_deadline"] = raw
	}
	delete(fields, "password")
	delete(fields, "password-stdin")
	if prompt && stdin {
		return errors.New("choose --password or --password-stdin")
	}
	if prompt || stdin {
		password, err := c.readPassword(stdin)
		if err != nil {
			return err
		}
		fields["enrollment_password"] = password
	}
	return c.request(method, path, fields, &course.Course{})
}

func (c *cli) print(value any) error {
	if c.json {
		return json.NewEncoder(c.out).Encode(value)
	}
	w := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
	courses := func(items []course.Course) {
		fmt.Fprintln(w, "CODE\tTITLE\tTERM\tSTATUS\tPASSWORD\tADD/DROP (UTC)\tPOLICY\tTEAM SIZE\tTEAM LOCK (UTC)\tINSTRUCTORS")
		for _, item := range items {
			status := "inactive"
			if item.Active {
				status = "active"
			}
			var instructors []string
			for _, i := range item.Instructors {
				instructors = append(instructors, fmt.Sprintf("%d (%s)", i.ProfessorID, clean(i.Role)))
			}
			lock := "-"
			if item.TeamLockDate != nil {
				lock = item.TeamLockDate.UTC().Format(time.RFC3339)
			}
			password := "-"
			if item.PasswordRequired {
				password = "required"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d-%d\t%s\t%s\n",
				clean(item.Code), clean(item.Title), clean(item.Term), status, password,
				item.AddDropDeadline.UTC().Format(time.RFC3339), item.TeamPolicy,
				item.MinTeamSize, item.MaxTeamSize, lock, strings.Join(instructors, ", "))
		}
	}
	switch v := value.(type) {
	case *[]resource.ProvisionerInfo:
		fmt.Fprintln(w, "ID\tNAME\tTYPE")
		for _, p := range *v {
			fmt.Fprintf(w, "%d\t%s\t%s\n", p.ID, clean(p.Name), clean(p.Type))
		}
	case *resource.ProvisionerInfo:
		fmt.Fprintf(w, "Created provisioner %d\n", v.ID)
	case *resource.ProvisionerDetail, *[]resource.ProvisionerType:
		enc := json.NewEncoder(c.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	case *healthResult:
		fmt.Fprintf(w, "Healthy %t\n", v.Healthy)
	case *resource.Grant:
		fmt.Fprintf(w, "Resource %d · %s\n", v.ID, v.Phase)
	case *[]resource.Grant:
		fmt.Fprintln(w, "ID\tSET\tOWNER\tOWNER ID\tTEAM ID\tPHASE\tNAME\tDEPENDENCIES")
		for _, g := range *v {
			fmt.Fprintf(w, "%d\t%d\t%s\t%d\t%d\t%s\t%s\t%v\n",
				g.ID, g.SetID, g.OwnerType, g.OwnerID, g.TeamID,
				g.Phase, clean(g.PublicName), formatBindings(g.Dependencies),
			)
		}
	case *resourceSetID:
		fmt.Fprintf(w, "Created resource set %d · %s\n", v.ID, clean(v.Name))
	case *[]resource.ResourceClass:
		fmt.Fprintln(w, "ID\tCLASS\tVERSION\tDESCRIPTION")
		for _, item := range *v {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", item.ID, clean(item.Name), clean(item.Version), clean(item.Description))
			fmt.Fprintf(w, "  Owners %v\n", item.OwnerTypes)
			for _, name := range slices.Sorted(maps.Keys(item.Dependencies)) {
				d := item.Dependencies[name]
				scope := string(d.Owner)
				if d.Owners != nil {
					var pairs []string
					for _, owner := range item.OwnerTypes {
						pairs = append(pairs, string(owner)+" → "+string(d.OwnerFor(owner)))
					}
					scope = strings.Join(pairs, ", ")
				}
				if d.SameProvisioner {
					scope += " · same provisioner"
				}
				fmt.Fprintf(w, "  %s · %s %s · %s · required %t\n",
					clean(name), clean(d.Class), clean(d.Version), clean(scope), d.Required)
			}
		}
	case *[]resource.TeamSet:
		fmt.Fprintln(w, "SET ID\tNAME\tCLASS\tVERSION\tOWNER\tPROVISIONER\tLIMIT\tGRANTS\tSTATE\tEXPIRES\tDEPENDENCIES\tCASCADE")
		for _, item := range *v {
			count := "-"
			if item.AllocationCount != nil {
				count = strconv.Itoa(*item.AllocationCount)
			}
			state := "available"
			if item.CourseInactive {
				state = "inactive"
			}
			expires := "-"
			if item.ExpiresAt != nil {
				expires = item.ExpiresAt.UTC().Format(time.RFC3339)
			}
			if item.Expired() {
				state = "expired"
			}
			if item.Deleting {
				state = "removing"
			}
			cascade := "-"
			if item.Plan != nil && len(item.Plan.IDs) > 1 {
				cascade = fmt.Sprintf("sets %v (%d grants)", item.Plan.IDs, item.Plan.Count)
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\t%s\n",
				item.ID, clean(item.SetName), clean(item.Name), clean(item.Version), item.OwnerType,
				item.ProvisionerID, item.Limit, count, state, expires, formatBindings(item.Dependencies), cascade)
		}
	case *[]course.TeamInvitation:
		if len(*v) == 0 {
			fmt.Fprintln(w, "No pending invitations.")
			break
		}
		fmt.Fprintln(w, "TEAM ID\tCOURSE\tTEAM NAME\tINVITEE\tSTUDENT ID")
		for _, inv := range *v {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\n", inv.TeamID, c.courseCode, clean(inv.TeamName), clean(inv.Username), inv.StudentID)
		}
	case *course.Team:
		printTeams(w, c.selectedCourse, []course.Team{*v})
	case *[]course.Team:
		printTeams(w, c.selectedCourse, *v)
	case *application.Dashboard:
		fmt.Fprintf(w, "%s · roles %s\n", clean(v.Username), clean(strings.Join(v.Roles, ", ")))
		if v.AcademicID != 0 {
			fmt.Fprintf(w, "Academic ID %d\n", v.AcademicID)
		}
		courses(v.Courses)
	case *course.Course:
		courses([]course.Course{*v})
	case *[]course.Course:
		courses(*v)
	case *[]course.RosterEntry:
		fmt.Fprintln(w, "STUDENT ID\tUSERNAME\tUNIVERSITY ID")
		for _, s := range *v {
			fmt.Fprintf(w, "%d\t%s\t%s\n", s.StudentID, clean(s.Username), clean(s.UniversityID))
		}
	case *application.DirectoryUser:
		fmt.Fprintf(w, "USERNAME\tUUID\tEFFECTIVE ROLES\tDIRECT ROLES\n%s\t%s\t%s\t%s\n", clean(v.Username), clean(v.ID), clean(strings.Join(v.Roles, ", ")), clean(strings.Join(v.DirectRoles, ", ")))
	}
	return w.Flush()
}

func confirmed(args []string) bool {
	return len(args) == 1 && args[0] == "--yes" || len(args) == 2 && ((args[0] == "--cascade" && args[1] == "--yes") || (args[0] == "--yes" && args[1] == "--cascade"))
}

func formatBindings(deps resource.Bindings) string {
	if len(deps) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(deps))
	for _, name := range slices.Sorted(maps.Keys(deps)) {
		parts = append(parts, fmt.Sprintf("%s=%d", clean(name), deps[name]))
	}
	return strings.Join(parts, ", ")
}
