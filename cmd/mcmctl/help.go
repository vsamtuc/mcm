package main

import (
	"fmt"
	"io"
	"strings"
)

const synopsis = "Usage: mcmctl [--home DIR] [--url URL] [--context NAME] [--course CODE] [--json] COMMAND"
const courseSelection = "Select the course with --course CODE, MCM_COURSE or the context default."
const teamSettings = `
      [--team-policy student|approval|instructor] [--min-team-size N]
      [--max-team-size N] [--team-lock RFC3339]`

type helpTopic struct {
	name, summary, notes string
	commands             []string
}

// Keep one syntax entry per command. Lowercase words at the beginning
// identify the command path, followed by flags or uppercase operands.
var helpTopics = []helpTopic{
	{"dashboard", "Show your identity, roles, academic ID and courses.", "", []string{"dashboard"}},
	{"course", "Browse, create and manage courses.", courseSelection + "\nListing and creating courses need no selection.", []string{
		"course list",
		"course mine                         Enrolled or managed courses, all for admins",
		"course available                    Courses students can join",
		"course get",
		"course create --code CODE --title TITLE --term TERM --deadline RFC3339" + teamSettings + "\n      [--password | --password-stdin]",
		"course update [--code CODE] [--title TITLE] [--term TERM] [--deadline RFC3339]" + teamSettings + "\n      Use --team-lock none to clear the deadline.",
		"course activate",
		"course deactivate",
		"course password [--show | --password-stdin | --clear]",
		"course export                       Includes the enrollment password if set",
		"course delete --yes                 Also removes enrollments and teams",
	}},
	{"enroll", "Join the selected course.", courseSelection, []string{"enroll [--password-stdin]"}},
	{"withdraw", "Leave the selected course.", courseSelection, []string{"withdraw"}},
	{"roster", "Manage enrolled students.", courseSelection + "\nSTUDENT accepts a username or ID. Prefix numeric usernames with @.", []string{
		"roster list [--unassigned]", "roster add STUDENT", "roster remove STUDENT",
	}},
	{"instructor", "Manage course instructors.", courseSelection + "\nPROFESSOR is a numeric professor ID.", []string{
		"instructor add PROFESSOR [primary|assistant]", "instructor remove PROFESSOR",
	}},
	{"team", "Manage teams, invitations and shared resources.", courseSelection + `
TEAM accepts a team name or ID. STUDENT accepts a username or ID (@123 for a numeric username).
Students can omit [TEAM] for their own team or a single pending invitation.`, []string{
		"team list [--status forming|pending|finalized|disbanded]",
		"team get [TEAM]",
		"team create NAME",
		"team update TEAM [--min-size N | --clear-min-size] [--max-size N | --clear-max-size]",
		"team invitations list [TEAM]        Pending invitations sent by the team",
		"team invitations mine               Pending invitations addressed to you",
		"team invite [TEAM] STUDENT",
		"team cancel [TEAM] STUDENT",
		"team accept [TEAM]",
		"team decline [TEAM]",
		"team leave [TEAM]",
		"team add TEAM STUDENT",
		"team remove TEAM STUDENT",
		"team rename TEAM NAME",
		"team ready [TEAM]",
		"team unready [TEAM]",
		"team approve TEAM",
		"team reject TEAM",
		"team finalize TEAM                  Finalize a forming team as a course manager",
		"team replace TEAM OLD_STUDENT NEW_STUDENT",
		"team disband TEAM --yes",
		"team acquire [TEAM] SET",
		"team release [TEAM] RESOURCE [--cascade] --yes",
	}},
	{"resource", "Inspect classes, manage sets and acquire or release grants.", courseSelection + "\nClasses and schemas need no course selection.\nCLASS, SET, GRANT and PROVISIONER are numeric IDs.", []string{
		"resource classes",
		"resource schema CLASS set|resource|status|secrets",
		"resource provisioners CLASS",
		"resource sets",
		"resource create-set CLASS [--name NAME] [--owner team|student|student-in-team]\n      [--depends NAME=SET]... [--provisioner PROVISIONER] [--expires-at RFC3339]\n      [--limit N] [--spec FILE|-]",
		"resource rename-set SET NAME",
		"resource remove-set SET [--cascade] --yes   Deletes all resources in the set",
		"resource grants",
		"resource kubeconfig GRANT            Prints private Kubernetes configuration",
		"resource secrets GRANT               Prints private credentials",
		"resource acquire SET [--for USERNAME]",
		"resource release GRANT [--cascade] --yes",
		"resource release-all [--yes]         Preview without --yes",
	}},
	{"provisioner", "Manage infrastructure connections.", "Admin access required.", []string{
		"provisioner types", "provisioner list", "provisioner get ID", "provisioner health ID",
		"provisioner create TYPE NAME [--spec FILE|-]",
		"provisioner update ID [--name NAME] [--spec FILE|-]",
		"provisioner remove ID --yes", "provisioner export ID-or-NAME         Credentials omitted",
	}},
	{"import", "Create from a YAML or JSON manifest.", "Use - to read from standard input.", []string{"import FILE|-"}},
	{"user", "Look up users and manage roles.", "Granting admin gives full control of the dedicated Keycloak realm.", []string{
		"user get USERNAME", "user grant UUID student|professor|admin", "user revoke UUID professor|admin",
	}},
	{"config", "List contexts and set the default context or course.", "Use --home DIR or MCM_HOME to override ~/.mcm for config.yaml and credentials.", []string{
		"config get-contexts", "config use-context NAME", "config set-course CODE", "config set-course --clear",
	}},
	{"login", "Sign in through Keycloak.", `Use --device to approve on another device and --offline for persistent access.
Without a context, set MCM_URL and MCM_ISSUER or use --url and --issuer.`, []string{
		"login [--context NAME] [--offline] [--device] [--issuer URL] [--client-id mcm]",
	}},
	{"logout", "Revoke and remove a saved session.", "", []string{"logout [--context NAME]"}},
	{"token", "Print the saved access token, refreshing if needed.", "Keep the output private.", []string{"token"}},
	{"version", "Show the CLI version or query the server.", "", []string{"version [--server]"}},
	{"health", "Check API readiness.", "", []string{"health"}},
	{"completion", "Print shell completion code.", "In Bash, run source <(mcmctl completion bash).", []string{"completion bash"}},
	{"help", "Browse the command reference.", "", []string{"help [TOPIC [SUBCOMMAND]]", "help all"}},
}

func printHelpIndex(out io.Writer) {
	fmt.Fprintln(out, synopsis)
	fmt.Fprintln(out, "\nCommands")
	for _, topic := range helpTopics {
		fmt.Fprintf(out, "  %-14s%s\n", topic.name, topic.summary)
	}
	fmt.Fprintln(out, `
Use --home DIR or MCM_HOME for an isolated configuration and credentials.
Global flags precede the command. Use MCM_URL and MCM_TOKEN for scripts.
Use MCM_DEV_USER only with the simulated local server.

Try "mcmctl help team", "mcmctl team finalize --help" or "mcmctl help all".`)
}

// A command path ends at its first flag or uppercase operand. Match whole
// words so "resource release" never includes "resource release-all".
func commandPath(line string) string {
	words := strings.Fields(line)
	for i, word := range words {
		if word[0] < 'a' || word[0] > 'z' {
			return strings.Join(words[:i], " ")
		}
	}
	return line
}

func matchesHelp(line, path string) bool {
	name := commandPath(line)
	return name == path || strings.HasPrefix(name, path+" ")
}

// A trailing --help may follow operands or flags. Keep the longest known
// command path and never echo argument values in the help output.
func helpPath(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	n := 1
	for _, topic := range helpTopics {
		if topic.name != args[0] {
			continue
		}
		for _, line := range topic.commands {
			words := strings.Fields(commandPath(line))
			for i := 0; i < len(words) && i < len(args) && words[i] == args[i]; i++ {
				n = max(n, i+1)
			}
		}
	}
	return args[:n]
}

func printHelp(out io.Writer, args []string) error {
	if len(args) > 0 && (args[len(args)-1] == "--help" || args[len(args)-1] == "-h") {
		args = args[:len(args)-1]
	}
	if len(args) == 0 {
		printHelpIndex(out)
		return nil
	}
	path := strings.Join(args, " ")
	all := path == "all"
	if all {
		printHelpIndex(out)
	}
	for _, topic := range helpTopics {
		if !all && topic.name != args[0] {
			continue
		}
		printed := false
		for _, line := range topic.commands {
			if !all && !matchesHelp(line, path) {
				continue
			}
			if !printed {
				if all {
					fmt.Fprintln(out)
				}
				fmt.Fprintln(out, topic.summary)
				fmt.Fprintln(out)
				printed = true
			}
			fmt.Fprintln(out, "  mcmctl "+line)
		}
		if printed && topic.notes != "" {
			fmt.Fprintln(out, "\n"+topic.notes)
		}
		if printed && !all {
			return nil
		}
	}
	if !all {
		return fmt.Errorf("unknown help topic %q, run mcmctl help to list topics", path)
	}
	return nil
}
