# mcmctl

Run `make cli` from the repository root to build `bin/mcmctl`. To install
on your Go binary path instead, run `go install ./cmd/mcmctl`. The examples
below assume `mcmctl` is on your PATH.

## Finding help

Run `mcmctl help` for the command index or `mcmctl help all` for the full
reference. Add a command or subcommand to narrow the output.

```sh
mcmctl help course
mcmctl help team invitations
mcmctl resource create-set --help
mcmctl team finalize -h
```

Help works without a login or a connection to MCM. Bash completion also
suggests topics after `mcmctl help`.

## Bash completion

Enable completion for the current Bash session with

```bash
source <(mcmctl completion bash)
```

For a local build outside your PATH, run this from the repository root
after `make cli`. It enables completion for `bin/mcmctl`, `./bin/mcmctl`
and the absolute path to the local binary.

```bash
source <(bin/mcmctl completion bash)
```

Try typing `mcmctl resource cr` and pressing Tab. For a list of supported
owner types, type `mcmctl --course CS101 resource create-set 2 --owner ` and press Tab
twice. File paths complete after `import` and `--spec`.

To load completion in future sessions, add the source line above to
`~/.bashrc` after setting your PATH. Alternatively, if you use the
`bash-completion` package, install a copy of the script and regenerate it
after upgrading the CLI.

```bash
dir="${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions"
mkdir -p "$dir"
mcmctl completion bash > "$dir/mcmctl"
```

The script uses Bash builtins. It works offline and leaves server-specific
values such as IDs and usernames for you to enter.

## Manifests

After signing in as an instructor or administrator, try the
[example course](../../examples/course.yaml) from the repository root.
Choose a unique course code and update all dates before reusing an export.

```sh
mcmctl import examples/course.yaml
mcmctl --course LAB2030 course export > course.yaml
mcmctl --json --course LAB2030 course export > course.json
# After editing course.yaml
mcmctl import - < course.yaml
```

Import creates a new course and its resource sets in a single transaction.
There is no overwrite. Select a managed course by code to export it.
The export includes course settings, instructor usernames and set definitions.
**Course exports include the shared enrollment password in clear text.**
Keep them private and change the password before reusing a course.
Students, teams, grants, resource credentials and sets being removed are excluded.
The importing professor becomes a primary instructor. An optional
`instructors` mapping assigns existing professor usernames to `primary` or
`assistant`. Set `active: false` to prepare a course before opening it.

Each key under `resource_sets` is a unique name of up to 63 lowercase ASCII
letters, digits and hyphens, beginning with a letter and ending with a letter
or digit. Use `--name lab-access` with `resource create-set` to specify one.
If omitted during creation, the server chooses a name based on the class.
Kubernetes sets default to `namespace`, `user-certificate`, `k8s-role` and
`k8s-rolebinding`. Repeated defaults gain suffixes such as `-2` and `-3`.
An explicitly requested name must be available within the course.

Use `mcmctl --course LAB2030 resource sets` to see the names and IDs. A course manager can
run `mcmctl --course LAB2030 resource rename-set 14 lab-access` to rename set 14.
Exports use the new name for the set and all references to it. IDs and
existing grants stay the same.

Each definition specifies `class`, `version` and `owner_type` (Student, Team
or StudentInTeam). The optional `spec` holds the driver configuration including
`limit`. Use RFC3339 timestamps for `expires_at` and other dates.

Each dependency maps a driver input to another set name in the same manifest.
Forward references work. Cycles, missing targets and incompatible dependencies
fail the import. Creating a course leaves acquisition to a separate action.

An explicit `provisioner` name overrides the entry for that class in
`default_provisioners`. The fallback is the built-in `"Null"` provisioner.
Quote this name in YAML because an unquoted Null is a null value.
Export includes the resolved name on each set.

Admins can separately manage [provisioner manifests](../../examples/provisioner.yaml).

```sh
mcmctl import examples/provisioner.yaml
mcmctl provisioner export lab-demo > provisioner.yaml
```

A provisioner export accepts a name or ID. The built-in Null target already
exists on every installation. Remote Kubernetes exports omit the token.
Supply a fresh `spec.config.token` securely before importing a remote target.
Keep sensitive inputs out of version control.

The API accepts one JSON or YAML object up to 1 MiB at `POST /api/manifests`.
Use `GET /api/manifests/courses/{ref}` or `GET /api/manifests/provisioners/{ref}`
for JSON exports. The generated JSON Schemas are available at
`GET /api/manifests/schemas/Course` and `GET /api/manifests/schemas/Provisioner`.
The driver separately validates each configuration. Use string keys and avoid
YAML aliases, merge keys, duplicate keys and multi-document streams.

## Sign in

For local Minikube, check the [Keycloak setup](../../deploy/kustomize/README.md#cli-login)
and run

```sh
export MCM_URL=http://mcm.minikube
export MCM_ISSUER=http://keycloak.mcm.minikube/realms/mcm
mcmctl health
mcmctl login
mcmctl dashboard
```

Open the printed URL in a browser on the same machine within five minutes.
Sign in or choose **Register** and follow Keycloak's verification steps.
The terminal reports success after MCM accepts the access token. Use
`login --issuer URL --client-id NAME` for a custom realm and client.
The client ID must match the one configured on the API.

Without named contexts, the CLI saves one session in the user configuration directory
(`~/.config/mcmctl/session.json` on Linux by default). This file contains
access and refresh tokens in plaintext with owner-only permissions on Unix.
Keep it private. The CLI refreshes expired tokens and refuses to send a
saved token to a different API URL. Use `mcmctl logout` to remove it and
request Keycloak logout. A new login replaces the saved session.

## Headless login

Set `MCM_URL` and `MCM_ISSUER` as above, then run

```sh
mcmctl login --device
mcmctl dashboard
```

Open the printed verification URL on a device that can reach the same
Keycloak realm. Enter the displayed code and approve your own sign-in.
The CLI polls until approval, denial or expiry. Press Ctrl+C to cancel.
This flow requires no local listener or SSH tunnel. The local Minikube
hostname must resolve on the device used to approve the login.

Both login modes save the same kind of session. An unsuccessful login
leaves the previous saved session intact. Unset `MCM_TOKEN` and
`MCM_DEV_USER` when using a saved session.

## Separate CLI homes

Use `--home DIR` before the command to select a configuration directory.
It takes precedence over `MCM_HOME`. With neither set, named contexts use
`~/.mcm` and single sessions use the OS configuration directory as before.

A custom home contains `config.yaml`, `credentials/<user>.json` and, for
logins without a context, `session.json`. The CLI never falls back to
personal session files from a custom home. Environment overrides such as
`MCM_TOKEN` still apply. Use a private directory with mode 0700.

```sh
mcmctl --home "$HOME/.mcm-test" config get-contexts
MCM_HOME="$HOME/.mcm-test" mcmctl --context professor dashboard
```

## Named contexts and offline login

A context selects one server and one local credential. Anyone can opt in to
persistent login with `--offline`, with or without a context. The first login
still requires browser approval. Add `--device` over SSH so you can approve
from another machine.

To try named contexts, start with [examples/mcmctl.yaml](../../examples/mcmctl.yaml).
From the repository root, copy it once and edit the example production URLs
before using `prod`. Review the API, issuer and CA before trusting a config.

```sh
mkdir -p ~/.mcm
chmod 700 ~/.mcm
test -e ~/.mcm/config.yaml || install -m 600 examples/mcmctl.yaml ~/.mcm/config.yaml
unset MCM_URL MCM_ISSUER MCM_TOKEN MCM_DEV_USER
bin/mcmctl config get-contexts
bin/mcmctl login --context local --offline --device
bin/mcmctl --context local dashboard
```

For another server or identity, add entries to `~/.mcm/config.yaml`. Set
`server` to the MCM API base URL, `issuer` to the Keycloak realm URL and
`client-id` to the public client ID. Use HTTPS outside local development.
An optional `certificate-authority` on a server adds a PEM CA bundle to
system trust for that context's API and issuer. Relative paths start at
the config directory.

User names are local credential labels. The account you choose in Keycloak
determines your identity and privileges. Check `dashboard` after login.
Use a separate user label for each server and account. Names start with
an ASCII letter or digit and may also contain dots, underscores and hyphens.

```sh
mcmctl login --context prod
mcmctl config use-context local
mcmctl course list
mcmctl --context prod course list
mcmctl --json config get-contexts
mcmctl logout --context prod
```

`use-context` rewrites the YAML file and sets the default for future commands.
The global `--context NAME` applies to one invocation. Login and logout also
accept it after the command name. Neither changes the default. Contexts
sharing a user share login, refresh and logout.

### Storage, expiry and recovery

- The CLI stores plaintext tokens under `~/.mcm/credentials/<user>.json`.
  Keep directories at mode 0700 and files at 0600 on Unix. Protect these
  files like private keys. With Remote SSH, credentials reside on the host
  running the CLI. Only use persistent access on a trusted host.
- The CLI binds credentials to the API URL, issuer and client ID. Log out
  before changing these fields or use a new credential label. A failed
  login leaves the old credential in place. Concurrent commands lock each
  credential during refresh and atomically save rotated tokens.
- Offline access survives browser logout. Keycloak can still revoke access
  or expire it under the realm's offline session limits. Repeat
  `mcmctl login --offline` if needed. Ordinary login uses a regular session.
- Run `mcmctl logout` before retiring or replacing an offline credential.
  It removes the local file and requests revocation from Keycloak. If the
  host is lost or revocation fails, revoke access in the Keycloak account
  console. Already issued access tokens can remain valid until expiry.

### Existing sessions and overrides

Without a config file, the single-session workflow above continues to work.
Creating the file leaves the old session untouched and switches to named
credentials. Log out before switching if you want to retire the old session.
Sign in once per new user. Moving the config aside restores single-session
mode. No tokens are copied automatically.

- A conflicting `MCM_URL` or `--url` fails for a named context. Login also
  checks `MCM_ISSUER` or `--issuer` and `--client-id`. Flags take precedence
  over their environment defaults.
- `MCM_TOKEN` and `MCM_DEV_USER` bypass saved contexts. Supply `MCM_URL` or
  `--url` explicitly. Unset both credentials for login, logout, token or an
  explicit context. Configuration commands operate locally.

## Supply an access token to another command

`mcmctl token` refreshes the saved session when needed and writes just
the access token and a newline to stdout. `mcmctl --json token` returns
an object with an `access_token` field. Neither prints the refresh token.
Avoid printing access tokens to the terminal or logging them in shell traces.

```sh
token=$(mcmctl token) && MCM_TOKEN="$token" ./my-script
unset token
```

Only the child command receives `MCM_TOKEN`. Obtain a fresh token for each
invocation. Regular `mcmctl` commands already use the saved session and
refresh it automatically.

## Work with courses

Course commands use the exact, case-sensitive code shown beside the course
title. **Positional course IDs have been removed.** For example, replace
`mcmctl roster list 1` with `mcmctl --course CS101 roster list` if course 1
has code CS101. Put global flags before the command.

The CLI selects a course in this order.

1. `--course CODE` for one command.
2. `MCM_COURSE` for the current environment.
3. The optional `course` field on the selected context in `~/.mcm/config.yaml`.

```sh
mcmctl config set-course CS101
mcmctl --context prod config set-course CS202
mcmctl config get-contexts
mcmctl course get
mcmctl --course CS202 roster list
mcmctl config set-course --clear
```

Each context can have its own course even when it shares credentials.
Configuration commands work offline. The server checks availability when
you run a course command. Update the selection after renaming a course.
When using `MCM_TOKEN` or `MCM_DEV_USER`, use the flag or environment variable
because these authentication modes bypass the saved context.

Listing, creating and importing courses need no selection. JSON responses
retain the API's numeric IDs. The following examples assume CS101 unless
otherwise specified.


`course mine` lists the same courses as `dashboard`. Students see their
enrollments, professors see courses they manage as primary instructors,
and admins see all courses. Staff roles take precedence over an inherited
student role. `--json course mine` returns just the course array.
`course available` is student-only and lists open courses you have yet to join.

`dashboard` also includes your academic ID if assigned. Replace the sample
professor IDs and student usernames with those in your deployment.
Roster changes accept student usernames or numeric IDs. Students must have
signed in to MCM at least once before an instructor can add them by name.

```sh
mcmctl course list
mcmctl course create --code CS101 --title "Operating Systems" \
  --term "Fall 2030" --deadline 2030-10-10T12:00:00+03:00
export MCM_COURSE=CS101
mcmctl course get
mcmctl course update --title "Introduction to Operating Systems"
mcmctl course deactivate
mcmctl course activate
mcmctl instructor add 7 primary
mcmctl instructor remove 7
mcmctl roster list
mcmctl roster add alice
mcmctl roster remove alice
```

Creation requires all four fields. Updates change only the supplied fields.
Deadlines use RFC 3339 with a time zone. Tables show UTC. Instructor roles
are `primary` (default, can manage the course) and `assistant`. Staff can
adjust the roster outside the enrollment period. Only admins can delete
a course with `mcmctl course delete --yes`, which also deletes its roster
and teams.

Students can enroll and withdraw while a course is active and before its
deadline. The server takes the student identity from the login.

```sh
mcmctl course available
mcmctl enroll
mcmctl course mine
mcmctl withdraw
```

### Enrollment passwords

The PASSWORD column shows which courses require a password.
`mcmctl enroll` prompts without echo when needed. Use the shared course
password from the instructor. Withdrawal does not require it.

Primary instructors and admins can add `--password` to `course create`
to protect a course immediately, or manage an existing course with

```sh
mcmctl course password          # set or rotate
mcmctl course password --show   # print the current shared password
mcmctl course password --clear  # restore open enrollment
```

Use a single nonblank line of up to 256 UTF-8 bytes without control characters.
For automation, use `--password-stdin` on `course create`, `course password`
or `enroll` with input redirected from a private file. Existing
enrollments are preserved when the password changes.

PostgreSQL and exported manifests contain the password in clear text.
Import restores `spec.enrollment_password` automatically. Quote passwords
in YAML, especially numeric ones. Remove the field for open enrollment.

## Teams

Course codes accept 1–16 ASCII letters, digits and internal hyphens.
Team names accept 1–63 lowercase ASCII letters, digits and internal hyphens.
Both must start with a letter. These rules apply to creation and renaming.

Every TEAM argument accepts a team name or numeric ID. Names match without
regard to case within the selected course. If a disbanded team's name has
been reused, the current team takes precedence. Use IDs for historical teams.
All student arguments to team commands accept usernames or student IDs,
including both sides of `team replace`. Use `@123` for the username `123`.

Students can omit the team argument for `get`, `invite`, `cancel`, `leave`, `ready`,
`unready`, `acquire` and `release`. These commands use the student's current
membership in the selected course. Staff must give a team name or ID, even if they
also have the student role.

For example, create a team and invite an enrolled student by username.
Usernames must uniquely identify a student in the selected course.

```sh
export MCM_COURSE=CS101
mcmctl team create red-team
mcmctl team invite student4
```

Run `mcmctl team invitations list` to see pending invitations **sent by your
team**. Course managers must specify the team, e.g. `mcmctl team invitations list red-team`.
Only members and course managers may see the outgoing list.

As the invited student, use `mcmctl team invitations mine` to see only pending
invitations **addressed to you** in this course. Both lists support `--json`.
Accepting one invitation automatically declines your other pending invitations
in the same course. Leaving the team does not restore those invitations.
Use `team accept red-team` or `team decline red-team` to respond by team
name. Numeric IDs such as `team accept 3` also work. Omit the team only
when there is exactly one pending invitation in the selected course.

```sh
export MCM_COURSE=CS101
mcmctl team invitations mine
mcmctl team accept red-team
mcmctl team get
mcmctl team ready
```

Use `team leave` to leave after joining or `team unready` to withdraw readiness
while still forming. A member can cancel a pending invitation with
`team cancel student4`. A manager can use `team cancel 3 student4` for team 3.
The final vote finalizes a student-managed team or submits an approval
request. The `instructor` policy disables student formation actions.
The formation deadline applies only to student changes.

Course managers can use the following commands. Use `--team-lock none`
on update to clear a deadline. An instructor can finalize a forming team
directly, or approve or reject a pending team.

```sh
mcmctl course update --team-policy approval --min-team-size 2 --max-team-size 5 --team-lock 2030-10-20T12:00:00Z
mcmctl roster list --unassigned
mcmctl team list --status pending
mcmctl team get red-team
mcmctl team rename red-team blue-team
mcmctl team add blue-team alice
mcmctl team remove blue-team alice
mcmctl team replace blue-team student4 alice
```

Choose the appropriate action for the team state from `team finalize blue-team`,
`team approve blue-team`, or `team reject blue-team`. Finalized membership edits keep the
team finalized. Replacement works even if minimum and maximum are equal.

### Team size exceptions

Course managers can override either limit, including after the formation
deadline. Omitted limits stay unchanged. Clear an override to follow the
course default again. The MIN and MAX columns mark inherited values with
`(course)`. JSON shows `null` for inherited limits.

```sh
mcmctl team update beta --min-size 2
mcmctl team update gamma --max-size 7
mcmctl team update delta --min-size 2 --max-size 2
mcmctl team update beta --clear-min-size
mcmctl team update delta --clear-min-size --clear-max-size
```

The effective range must fit current members. Forming teams may be below
the minimum. Changing the effective minimum resets readiness on unfinished
teams and returns pending teams to forming.

### Provisioners and resource sets

Admins can inspect the configuration schemas and manage provisioners.
For a new demo provisioner assigned ID 2, the workflow is

```sh
mcmctl provisioner types
mcmctl provisioner list
echo '{}' | mcmctl provisioner create demo lab --spec -
mcmctl provisioner get 2
mcmctl provisioner update 2 --name teaching
mcmctl provisioner health 2
mcmctl provisioner remove 2 --yes
```

Use `--spec FILE` or `--spec -` on update to replace the JSON or YAML configuration.
A provisioner must be unused before removal. Null (ID 0) is read-only.

Course managers can offer a simulated resource to each finalized team.
For example, if the demo class ID is 1 and CS101 is selected, run

```sh
mcmctl resource classes
mcmctl resource provisioners 1
mcmctl resource schema 1 set > set.schema.json
echo '{"prefix":"lab","deferred":true}' > set.json
mcmctl resource create-set 1 --provisioner 0 --limit 2 --spec set.json
mcmctl resource sets
```

When a course is inactive, `resource sets` marks otherwise available sets
as inactive. Both direct and delegated acquisitions return HTTP 409.
Existing grants can still be released.

Add `--expires-at 2030-06-30T18:00:00Z` to `resource create-set` to end all
grants at a shared deadline. Use RFC 3339 with a time zone. The earliest
prerequisite deadline also applies, even when you omit this option.
`resource sets` shows the effective deadline in UTC. Expired sets stay
visible while MCM releases their grants in dependency order.

Omit `--provisioner` to select Null. Omit `--limit` for one allocation per team. Each set has its own limit.
Use `--spec -` to read JSON or YAML from standard input. The demo flag `deferred`
requests a second step for apply and delete. The schema command also
accepts `resource` and `status`. Use `team get` to check progress after
acquisition and release. A grant holds capacity until deletion completes.

For a finalized team, `team get` shows available resource set IDs and existing
allocations. As a member run `mcmctl team acquire 5` to request a resource
from set 5. A current member can release it for the whole team with
`mcmctl team release 12 --yes`. A manager can use `mcmctl team release 3 12 --yes`.
After releasing all allocations, a manager can permanently retire team 3
with `mcmctl team disband 3 --yes`.

### Release all resources in a course

Deactivation leaves existing grants in place. To close a course and release
its resources, a primary instructor or admin can run

```sh
mcmctl course deactivate
mcmctl resource grants
mcmctl resource release-all
mcmctl resource release-all --yes
```

Without `--yes` the command only previews the count. With `--yes` it takes
a fresh snapshot and requests deletion of all current grants, including
pending and failed acquisitions. Data may be permanently lost. Check
`mcmctl resource grants` for progress. The sets remain available for reuse.
You can also release all grants on an active course where new requests
remain possible.

### Acquire and release for a student

Primary instructors and admins can request resources for a student by
enrolled username. For example, to acquire set 5 for Alice in CS101,
inspect the result and then release it if the returned grant ID is 12, run

```sh
mcmctl resource acquire 5 --for alice
mcmctl resource grants
mcmctl resource release 12 --yes
```

Team grants belong to Alice's entire finalized team. A membership grant
belongs to Alice in that team. The usual prerequisites and limits apply.
Release uses the grant ID, so no username is needed.

### Named dependencies

Use `resource classes` to see each input's class, version and owner.
The following example assumes CS101, demo class 1 and newly created
set IDs 14, 22 and 47. As the course manager, run

```sh
mcmctl resource create-set 1 --owner student
mcmctl resource create-set 1 --owner team
mcmctl resource create-set 1 --owner student-in-team \
  --depends account=14 --depends namespace=22
mcmctl resource sets
```

Each prerequisite set must have a limit of one per owner. Students request
their own accounts. One member of a finalized team requests its namespace.

```sh
mcmctl resource acquire 14
mcmctl resource acquire 22
mcmctl resource grants
```

Once both grants are active, run `mcmctl resource acquire 47`.
Use `mcmctl --json resource grants` to inspect the exact bindings.
Use `mcmctl resource release 12 --yes` for your own student or membership
grant, or a shared grant of your finalized team. Release dependents first.
After deletion completes you can acquire again. Course managers can also
release grants and add `--cascade` to include all dependents. The sets remain.

### Remove a resource set

As a course manager, review the resource count with `mcmctl resource sets`.
To permanently remove set 5 from CS101 **and delete all its resources
across all teams**, run `mcmctl resource remove-set 5 --yes`. The command
acknowledges the request. Repeat the listing to see the remaining count.
If other sets require this one, review the removal preview in
`mcmctl resource sets`. Use `mcmctl resource remove-set 5 --cascade --yes`
to permanently delete the dependent sets and their grants as well. Each set
disappears once its grants and dependent sets are gone.

## Manage roles as an MCM admin

Use the Keycloak UUID from the exact username lookup. Grants keep other
roles. **Granting admin gives full control of the dedicated Keycloak realm.**
Only direct professor and admin roles can be revoked. Have the affected
user sign in again to see the change.

```sh
mcmctl user get alex
id=$(mcmctl --json user get alex | jq -er .id)
mcmctl user grant "$id" professor
mcmctl user revoke "$id" professor
```

## Scripts and simulated users

Global flags precede the command. `--url` overrides `MCM_URL`. Set
`MCM_URL` and supply an access token through `MCM_TOKEN` for unattended
use. This skips saved credentials and automatic refresh. Use HTTPS
outside local development. Errors go to stderr with nonzero exit status.
`--json` emits JSON on stdout, including `{"ok":true}` for empty successes.

```sh
mcmctl --json course list | jq -r '.[] | [.id, .code, .title] | @tsv'
```

With the [simulated development server](../../README.md#local-development)
running, try the following in a shell without `MCM_TOKEN`. Role administration
requires Keycloak and is unavailable in this mode.

```sh
export MCM_URL=http://localhost:8080
export MCM_COURSE=CS101
export MCM_DEV_USER='sub=teacher&username=Alex&roles=professor'
mcmctl course create --code CS101 --term Fall --title Systems --deadline 2030-10-10T12:00:00Z
MCM_DEV_USER='sub=student&username=Jo&roles=student' mcmctl enroll
mcmctl roster list
unset MCM_DEV_USER
```

### Reveal grant credentials

With [OpenBao Transit](../../deploy/kustomize/README.md#openbao-transit)
configured, a manager can create a demo set that generates a sample password.

```sh
mcmctl resource schema 1 secrets
echo '{"credential":true}' | mcmctl resource create-set 1 --owner student --spec -
mcmctl --json resource grants
```

After acquisition, look for `has_secrets` on an active grant. Run
`mcmctl resource secrets 12` to print the private JSON for grant 12.
Keep this output out of logs and shared terminals. The UI offers **Reveal
credentials**. The eligible owner, current members of an owning team,
primary course instructors and MCM admins may reveal credentials.
Personal Kubernetes keys are restricted to the student and MCM admins.
An individual membership grant is private from other students.

### Student Kubernetes credentials

First [enable certificate signing](../../deploy/kustomize/README.md#student-certificate-signing).
Use `mcmctl resource classes` and `mcmctl resource provisioners 3` to check IDs.
For example, a course manager offers class 3 to students in CS101 using
provisioner 2. Choose a future UTC deadline at least 11 minutes away.

```sh
mcmctl resource create-set 3 --owner student --provisioner 2 \
  --expires-at 2027-06-30T18:00:00Z
```

As a student, substitute the returned set ID for 8 and grant ID for 12.
Wait for the grant to become active before exporting its private kubeconfig.

```sh
mcmctl resource acquire 8
mcmctl resource grants
umask 077
mcmctl resource kubeconfig 12 > alice.kubeconfig
kubectl --kubeconfig=alice.kubeconfig auth whoami
```

Keep the file private. The JSON from `resource secrets` also contains PEM
`private_key` and `certificate` fields. A new grant in the same set can reuse
the pair until expiry. A downloaded key continues to work after release
until the certificate expires. Roles and bindings are managed separately.

### Kubernetes namespaces

An MCM admin can register the cluster hosting MCM with an empty spec.
The type appears only when the server has an in-cluster identity. Use
`mcmctl provisioner list` to find the assigned ID.

```sh
mcmctl provisioner create kubernetes-local teaching
```

All local targets use the same API pod identity. The deployment operator
must [enable namespace permissions](../../deploy/kustomize/README.md#local-kubernetes-provisioner)
once per cluster. No kubeconfig, token or OpenBao setup is required for the
local provisioner. The normal namespace class and resource commands apply.

For a separate Kubernetes cluster, use HTTPS for the MCM API and
enable [Transit](../../deploy/kustomize/README.md#openbao-transit). Store the
following JSON in a private file outside the repository. Supply a real
target address and bearer token. For a private CA, add `certificateAuthority`
containing the PEM bundle as a JSON string.

```json
{
  "server": "https://api.teaching.example.edu:6443",
  "token": "<target service account token>"
}
```

The target identity needs `get`, `create` and `delete` on core `namespaces`.
Those permissions can affect the whole cluster. Use a dedicated teaching
cluster or admission controls to enforce isolation. The health check calls
`GET /version` and verifies connectivity. It does not verify authorization
for namespace operations. Rotate expiring tokens with a complete replacement
spec at the same server. Use `--spec -` to read JSON or YAML from standard input.

```sh
mcmctl provisioner create kubernetes teaching --spec /secure/cluster.json
mcmctl provisioner health 2
mcmctl provisioner update 2 --spec /secure/rotated-cluster.json
```

Replace the example IDs with the IDs returned by your deployment. A
course manager can offer one namespace per finalized team in CS101.

```sh
mcmctl resource classes
mcmctl resource provisioners 2
echo '{"prefix":"lab"}' | mcmctl resource create-set 2 --provisioner 2 --owner team --spec -
```

Prefixes start with a lowercase letter and allow lowercase letters and digits
up to 12 characters. A member can acquire set 7 and check the assigned name.

```sh
mcmctl resource acquire 7
mcmctl resource grants
```

The grant creates a namespace. Student Kubernetes authentication and role
bindings are separate. Releasing or expiring the grant permanently deletes
the namespace and its contents.

### Kubernetes Roles and RoleBindings

Use the same [RBAC-enabled provisioner](../../deploy/kustomize/README.md#namespaced-rbac)
for all four sets. Confirm the class IDs with `mcmctl resource classes`.
This example uses CS101, provisioner 2 and a student credentials set
with ID 8. Replace each example set ID with the ID returned by MCM.

```sh
cat >reader.json <<'JSON'
{
  "name": "pod-reader",
  "rules": [
    {"apiGroups": [""], "resources": ["pods"], "verbs": ["get", "list", "watch"]}
  ]
}
JSON

# Personal namespace (set 9), Role (10), and binding (11).
mcmctl resource create-set 2 --provisioner 2 --owner student
mcmctl resource create-set 4 --provisioner 2 --owner student \
  --depends namespace=9 --spec reader.json
mcmctl resource create-set 5 --provisioner 2 --owner student \
  --depends role=10 --depends credentials=8

# Team namespace (12), shared Role (13), and per-member binding (14).
mcmctl resource create-set 2 --provisioner 2 --owner team
mcmctl resource create-set 4 --provisioner 2 --owner team \
  --depends namespace=12 --spec reader.json
mcmctl resource create-set 5 --provisioner 2 --owner student-in-team \
  --depends role=13 --depends credentials=8
```

Students explicitly acquire credentials and the namespace. Once the namespace
is active, acquire the Role. Once the Role and credentials are active,
acquire the binding. One team member acquires the shared namespace and Role.
Each member acquires their own binding.

Use `mcmctl resource grants` to find the namespace and credential grant ID.
After exporting the kubeconfig, verify access with
`kubectl --kubeconfig=alice.kubeconfig -n cs101-s-alice auth can-i list pods`.
