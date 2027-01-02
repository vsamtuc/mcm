# Multiuser Cluster Manager

MCM manages courses, teams and access to shared infrastructure. See
[ARCHITECTURE.md](ARCHITECTURE.md) for the application boundaries, open
enrollment and resource drivers.

## Versions

MCM uses annotated Git tags of the form `vMAJOR.MINOR.PATCH`, with numbered
prereleases such as `v0.1.0-beta.1`. The API and CLI may change during beta.
The database migration number is independent of the release version.

To compare the installed CLI and running server, run

```sh
mcmctl version
mcmctl --url http://mcm.minikube version --server
```

Both commands accept the global `--json` flag. The server also displays its
version in the UI and exposes it without login at `GET /api/version`.
Run `mcm --version` or `mcmctl --version` to check a binary offline.

For a release, tag a clean commit before building. `make cli` and
`make dev-build` use the Git description, including the distance and commit
hash after a tag and a `-dirty` suffix for tracked edits. Direct Go builds
use the Go module version when available. For builds outside a Git checkout,
supply `VERSION` to Make or pass `--build-arg VERSION=...` to Docker.
Builds without version information report `devel`.

## Reusable course definitions

Start with the [example course](examples/course.yaml) or export an existing
course to YAML with `mcmctl --course CODE course export > course.yaml`. **This file
includes the enrollment password if set.** Edit the code,
term and deadlines, then run `mcmctl import course.yaml`. See the
[manifest guide](cmd/mcmctl/README.md#manifests) for JSON, dependencies,
permissions and separate provisioner definitions.

When creating a resource set on the course page, switch between Fields,
JSON and YAML. The editor uses the driver's set schema. Every resource set
has a unique name within its course. Leave the field blank for a class-based
name such as `namespace` or `namespace-2`. Use **Rename** on the course page
or `mcmctl --course CODE resource rename-set SET NAME` to change it. Renaming keeps
existing resources and dependencies intact.

The API returns both `id` and `name` on set creation. To rename a set, send
`{"name":"lab-access"}` to `PUT /api/courses/{id}/team-sets/{set}/name`.
A duplicate name returns HTTP 409.

## Command line

Build the [mcmctl CLI](cmd/mcmctl/README.md) with `make cli`. To connect to
the local Minikube deployment, run

```sh
export MCM_URL=http://mcm.minikube
bin/mcmctl login --issuer http://keycloak.mcm.minikube/realms/mcm
bin/mcmctl dashboard
bin/mcmctl --json course list
```

Open the printed link on the same machine. For a headless client, use
`bin/mcmctl login --device --issuer http://keycloak.mcm.minikube/realms/mcm`
and approve on a device with access to that realm. See the [token guide](cmd/mcmctl/README.md#supply-an-access-token-to-another-command)
for passing credentials to scripts. On an existing realm, complete the
[CLI setup](deploy/kustomize/README.md#cli-login) once before login.
For multiple accounts or persistent access, see
[named contexts and offline login](cmd/mcmctl/README.md#named-contexts-and-offline-login).
Select a course with `--course CODE`, `MCM_COURSE` or `mcmctl config set-course CODE`.
Students can use `mcmctl team get` to see their team in the selected course.
See the [course guide](cmd/mcmctl/README.md#work-with-courses) for examples.
Run `bin/mcmctl help` for the index, `bin/mcmctl help team` for a topic or
`bin/mcmctl help all` for the full reference.

## Local development

Use Go 1.25.3 or newer. From the repository root, run

```sh
MCM_DEVEL_MODE=1 go run ./cmd/mcm
```

Open [the dashboard](http://localhost:8080/) or [courses](http://localhost:8080/courses).
This mode uses an empty in-memory store and a simulated administrator.
Restarting clears all changes. The server listens on port 8080 on all
interfaces and accepts caller-supplied identities. Use only on a trusted
development machine.

```sh
curl -fsS http://localhost:8080/readyz
curl -fsS -H 'Content-Type: application/json' \
  -d '{"code":"CS101","title":"Introduction","term":"Fall","add_drop_deadline":"2030-10-10T12:00:00Z"}' \
  http://localhost:8080/api/courses
curl -fsS -H 'X-MCM-Dev-User: sub=demo&roles=student' \
  http://localhost:8080/api/courses
```

## Courses and enrollment

Professors create courses at `/courses` and are assigned as primary
instructors. Open a course to edit it, change its active status, assign
instructors, or manage its roster. Administrators can manage all courses.
Use the MCM professor or student number shown on the user's dashboard for
manual assignments. Each user needs to sign in once to get a number.

Students can enroll for free or withdraw at `/enroll` while the course
is active and before its required add/drop deadline. The browser uses UTC.
Primary instructors and admins can require an enrollment password at creation
or set one later on the course page. The API accepts an optional
`enrollment_password` on course creation. Course responses expose
`password_required`. For protected courses, send `{"password":"…"}` in the
self-enrollment PUT body. A missing or incorrect password returns HTTP 403
with code `enrollment_password_required`. Withdrawals need no password.

The shared password is stored in clear text in PostgreSQL for distribution
by primary instructors and admins. Course exports include it automatically.
Treat database backups and exported manifests as private. Choose a dedicated
course password and never reuse a personal or Keycloak password.

Changing or removing the password leaves the roster unchanged. Closed courses
stay on enrolled students' dashboards. Staff can still adjust the roster
directly without a password.

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/courses` | Create with code, title, term and RFC 3339 `add_drop_deadline` |
| PUT | `/api/courses/{id}` | Change supplied fields, including `active` and `add_drop_deadline` |
| PUT or DELETE | `/api/courses/{id}/enrollment-password` | Set or rotate with `{"password":"…"}`, or DELETE to remove |
| POST | `/api/courses/{id}/enrollment-password/reveal` | Reveal the current password as a primary instructor or admin |
| GET | `/api/me` | Read my username, roles, academic ID if assigned, and dashboard courses |
| GET | `/api/me/available-courses` | List open courses I can still join |
| GET | `/api/me/courses` | List my enrollments |
| PUT or DELETE | `/api/me/courses/{id}` | Enroll or withdraw as the signed-in student |
| GET | `/api/courses/{id}/students` | View the roster as a course manager |
| PUT or DELETE | `/api/courses/{id}/students/{studentID}` | Add or remove a student as a course manager |

## Teams

Open **Teams** on a course card in the dashboard. Each student can belong to
one current team per course. A course defaults to 1–4 members per team and
the `student` formation policy. Choose the policy, size range and optional
formation deadline in the course editor or [CLI](cmd/mcmctl/README.md#teams).

| Policy | How teams form |
| --- | --- |
| `student` | Students create and join teams by invitation. The last ready vote finalizes the team. |
| `approval` | Unanimous readiness submits the team for instructor approval. |
| `instructor` | Only course managers assemble and finalize teams. |

In the web UI, course managers can type a username to find students and
instructors who have signed in to MCM. Team additions and replacements
suggest unassigned students from the course.

Creating a team as a student joins it automatically. Invite classmates by
their exact username in the web UI. The roster stays private. The CLI and
API still use the student ID shown on their dashboard. Invitations appear on the
Teams page and in the CLI. They do not reserve places or send email.
Members can mark themselves ready once the team is within the size range.
Membership changes clear readiness. Pending teams are frozen for review.
Rejection returns the team to forming and clears readiness.

The deadline closes student changes. It never finalizes or disbands a team.
Primary instructors and admins can review pending teams, assign unassigned
students, finalize eligible teams directly or disband incomplete ones.
They can also use **Edit team size** to override either course limit for
one team. Leave a field blank to inherit the current course value, including
future changes. A change to the formation policy or a team's effective
minimum returns affected unfinished teams to forming and clears readiness.
Changing only the maximum preserves readiness.

Finalized teams cannot reopen. Managers can edit their membership within
the size range, including replacing a member in one step. Students cannot
withdraw unilaterally from a course while in a pending, finalized or
instructor-managed team. A permitted withdrawal clears active membership.

Finalization creates no resources. Members explicitly acquire resources
from configured team sets. MCM manages Kubernetes namespaces, student client certificates, Roles, RoleBindings and simulated grants.
External permission updates remain separate. Managers must release all team resources before disbandment or
course deletion. Disbandment retains history and frees the students and
name for a new team with a new ID and its own allocations.

### Provisioners

Admins can open **Provisioners** to create, inspect, edit and remove targets
or check health. The built-in **Null** target (ID 0) is read-only. Use it for
classes that need no external service. The demo class also accepts targets
of type `demo`. Create one with `{"name":"lab","type":"demo","spec":{}}`.
Set its spec to `{"unhealthy":true}` to simulate a failed health check.

| Method | Admin endpoint | Purpose |
| --- | --- | --- |
| GET | `/api/provisioner-types` | List types and JSON Schemas |
| GET, POST | `/api/provisioners` | List targets or create one |
| GET, PUT, DELETE | `/api/provisioners/{id}` | Inspect, change name or spec, or remove |
| POST | `/api/provisioners/{id}/health` | Check health on demand (503 on failure) |

Admins can read back the public settings of `kubernetes-local` targets in
the UI, API and CLI. External Kubernetes configuration remains write-only.
An omitted spec on update preserves the existing configuration. Type is
immutable. Changes affect all sets sharing the provisioner on their next
operation. A busy target, duplicate name or attempt to remove a referenced
target returns HTTP 409. Wait for set cleanup to finish before removal.

### Student Kubernetes credentials

After an administrator [enables signing](deploy/kustomize/README.md#student-certificate-signing),
a course manager can create a **kubernetes-credentials v1** set with a required UTC
expiry. A student can acquire one grant without joining a team. On the Teams page,
**Reveal credentials** downloads a ready-to-use kubeconfig. The [CLI](cmd/mcmctl/README.md#student-kubernetes-credentials)
can export the same file. Only that student and MCM administrators can retrieve it.

The cluster authenticates Alice as `mcm:alice`. Grant permissions separately with
Kubernetes RBAC. Certificates from different sets for Alice authenticate as the
same user. **Release cannot revoke a downloaded certificate.** Remove applicable
RoleBindings to withdraw access and avoid reassigning usernames while certificates
remain valid.

### Kubernetes namespaces

On Kubernetes an MCM admin can use `kubernetes-local` with `{}` to target the
hosting cluster using the API pod identity. See [local cluster permissions](deploy/kustomize/README.md#local-kubernetes-provisioner).

With [OpenBao Transit](deploy/kustomize/README.md#openbao-transit) enabled,
an MCM admin can register a Kubernetes API endpoint using **Provisioners**
or [mcmctl](cmd/mcmctl/README.md#kubernetes-namespaces). The configuration
is write-only. No additional Secret or permissions in the MCM hosting
cluster are required to register a target.

Course managers select `kubernetes-namespace v1`, the target cluster and
an owner type. A set accepts an optional prefix and per-owner limit.
For course `CS101`, team `dragons` and student `alice`, the three owner types
produce `cs101-t-dragons`, `cs101-s-alice` and `cs101-t-dragons-s-alice`.
A prefix such as `lab1` goes immediately after the course code. Additional
grants with the same name get `-2`, `-3` and so on. Renaming a course or
team affects future grants only. Keycloak usernames remain unchanged.

MCM shows the namespace name once the manifest is applied. The namespace
alone grants no Kubernetes permissions to the owner.

**Release deletes the namespace and its contents**, including workloads
created outside MCM. This also applies to expiration and other automatic
cleanup. Use a dedicated teaching cluster and appropriately scoped credentials.

### Kubernetes access to personal and team namespaces

Use the course **Resource sets** forms or [mcmctl](cmd/mcmctl/README.md#kubernetes-roles-and-rolebindings).
Select the same [provisioner](deploy/kustomize/README.md#namespaced-rbac) for all four sets.

| Set | Personal access | Team access | Required dependencies |
| --- | --- | --- | --- |
| Kubernetes credentials | Student | Student | None |
| Kubernetes namespace | Student | Team | None |
| Kubernetes Role | Student | Team | `namespace` |
| Kubernetes RoleBinding | Student | StudentInTeam | `role`, `credentials` |

Define one Role per set. Choose a lowercase DNS label unique in the namespace
and supply Kubernetes resource rules. The binding derives its namespace,
role and student identity from the two dependencies. No extra spec is needed.
Each grant requires explicit acquisition. Removing a team member releases
their membership binding while preserving personal access and shared objects.
Other bindings for the same identity can still grant permissions.

### Resource sets and dependencies

On the managed course page, open **Resource sets** and choose the class and
owner. `Student` requires enrollment. `Team` and `StudentInTeam` also require
membership in a finalized team. The latter creates a personal allocation
within that team. Choose a provisioner and a positive limit per owner.
Only sets with limit 1 can be prerequisites.

For example, create a student account set and a team namespace set. If
their IDs are 14 and 22, create a `StudentInTeam` demo set with `account`
bound to 14 and `namespace` bound to 22. The equivalent request body is

```json
{"class_id":1,"owner_type":"StudentInTeam","dependencies":{"account":14,"namespace":22}}
```

On **Teams**, a student acquires their account and a team member acquires the
shared namespace. Wait for both to become active before requesting the
membership grant. The demo driver simulates these steps. The optional
`member` input can also reference another membership set.

Primary instructors and admins can open **Manage resources** from the course
page. Search by username, team, class or resource ID. Filter by owner type,
set and phase, or select a column heading to change the sort order.
**View grants** opens the same page filtered to one set.

To acquire on behalf of a student, choose an enrolled username and set.
For team and membership sets, MCM resolves the student's finalized team.
Enrollment, capacity and dependency checks apply just as they do for a
student request. Release a grant from its row by confirming the action.
A cascade can affect grants outside the current filters.

On **Teams**, students can choose **Release** for their own personal and
membership grants. Any current member of a finalized team can release a
shared grant after confirming that the entire team will lose it. Release
keeps the set available. Refresh after cleanup to acquire a new grant.

Release dependent grants first. A prerequisite returns HTTP 409 while any
dependent still exists, including one being deleted. Only managers can
request cascades or remove sets. Explicit cascade includes all direct
and indirect dependents. Review the affected set IDs and grant count before
confirming a set cascade. Releasing a grant preserves the set. Membership
removal reclaims that student's membership grants. Withdrawal also reclaims
personal grants. Both preserve shared team grants.

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/resource-classes/{id}/schemas/{kind}` | Export a JSON Schema for `set`, `resource`, `status` or `secrets` |
| GET | `/api/resource-classes` | Discover supported classes and versions when signed in |
| GET | `/api/courses/{id}/provisioners?class_id=1` | Discover compatible IDs, names and types as a course manager |
| GET | `/api/courses/{id}/team-sets` | List all owner types and bindings. Managers also see removal previews |
| POST | `/api/courses/{id}/grants/{grant}/secrets` | Reveal active credentials. Personal Kubernetes keys require the student or an MCM admin |
| GET | `/api/courses/{id}/grants` | List grants visible to the caller |
| POST | `/api/courses/{id}/team-sets/{set}/acquire` | Send an empty body for self-service or `{"username":"alice"}` as a course manager |
| DELETE | `/api/courses/{id}/grants/{grant}` | Release as owner, current team member for a shared grant, or manager |
| POST | `/api/courses/{id}/team-sets` | Create a set as a manager with e.g. `{"class_id":1,"limit":2}` |
| DELETE | `/api/courses/{id}/team-sets/{set}` | Request permanent removal of the set and all its grants as a manager (HTTP 202) |

The acquisition endpoint returns HTTP 201 and a grant with its owner,
phase and bound prerequisite IDs. A manager releases a grant using the
same DELETE endpoint and its grant ID. Only managers can append
`?cascade=true` to include dependents.
The existing `team-sets` path supports all three owner types. The default
`owner_type` is `Team`. Set `provisioner_id` when creating a set. Omitting it selects Null (ID 0).
The optional `spec` object accepts a demo name prefix and a flag to
simulate delayed completion. For example, submit
`{"class_id":1,"limit":2,"spec":{"prefix":"lab","deferred":true}}`.
The create response includes the new set ID. Team responses include the
limit and a phase for each resource ID. A full set returns HTTP 409 on
acquisition. Apply and release run asynchronously. Refresh the Teams page
or use `mcmctl team get` to see progress. The worker retries failures
automatically. Capacity remains occupied until deletion completes.

### Team API

Use `GET /api/courses/{id}/teams` to list visible teams. Students see their
own team and invitations. Only members and course managers see member lists.
Send a JSON object to `POST /api/courses/{id}/teams` to change a team.
The response is the affected team. List unassigned students as a manager
with `GET /api/courses/{id}/students?unassigned=true`.

| Action | Additional fields | Who |
| --- | --- | --- |
| `create` | `name` | Enrolled student or manager |
| `invite` | `team_id`, `student_id` | Team member |
| `cancel` | `team_id`, `student_id` | Team member or manager |
| `accept`, `decline` | `team_id` | Invited student |
| `leave` | `team_id` | Team member |
| `add`, `remove` | `team_id`, `student_id` | Manager |
| `rename` | `team_id`, `name` | Manager |
| `update` | `team_id` and either or both of `min_team_size`, `max_team_size` | Manager |
| `ready`, `unready` | `team_id` | Member of a forming team |
| `approve`, `reject` | `team_id` | Manager reviewing a pending team |
| `finalize`, `disband` | `team_id` | Manager |
| `replace` | `team_id`, `student_id`, `replacement_id` | Manager |
| `acquire` | `team_id`, `set_id` | Finalized team member |
| `release` | `team_id`, `resource_id` | Finalized team member or manager |

For team size changes, omit a field to keep its override or send `null`
to inherit the course default. For example, this sets a minimum of two
and restores the course maximum for team 3.

```json
{"action":"update","team_id":3,"min_team_size":2,"max_team_size":null}
```

For example, `{"action":"invite","team_id":3,"student_id":17}` invites student
17 to team 3. Use `team_formation_policy`, `min_team_size`, `max_team_size` and `team_lock_date` (RFC 3339) on course
creation or update. To remove an existing lock send `{"clear_team_lock":true}`
to the course update endpoint. The lock cannot precede the add/drop deadline.

## Checks

```sh
go vet ./...
go test -short -race ./...  # skips PostgreSQL
go test -race ./...         # requires Docker for Testcontainers
```

For a live deployment, see the [course lifecycle test](tests/e2e/README.md)
for account setup, `make test-e2e` and cleanup instructions.

`bash scripts/dev.sh` also formats Go files before running vet and the full
race suite. The PostgreSQL tests use disposable databases, including a
historical schema fixture from commit `d5c9da7`.

## Database migrations

Outside development mode, MCM requires `DATABASE_URL` and a clean schema at
**version 15**. The application checks this on startup. Run migrations
separately using the [Kubernetes job](deploy/kustomize/README.md) or an
installed golang-migrate CLI against the intended database.

```sh
migrate -path db/migrations -database "$DATABASE_URL" version
migrate -path db/migrations -database "$DATABASE_URL" up
```

Back up existing databases before upgrading. Several versions of the initial
SQL circulated under version 1. Migration 0002 supports both the checked-in
schema and the earlier layout with `full_name` and no resource tables.
It preserves legacy email and team audit data, uses existing names as
usernames, and initializes missing course timestamps from creation time.
Existing courses without an active flag become active. Check these values
before opening enrollment.

Migration 0003 preserves existing deadlines. Earlier versions set both the
deadline and team lock to the creation time. The migration clears that
placeholder team lock and allows courses without a scheduled team lock.
Set a future deadline to reopen an existing course. If a team lock is set,
the deadline cannot be later than that lock.

Migration 0004 adds team policies, size ranges, readiness and lifecycle
timestamps. Review courses with zero maximum size before upgrading. Choose
a positive maximum for each. Legacy pending and active teams become forming,
except teams with allocations, which become finalized. Historical transition
times remain unknown. Rolling back loses readiness and policy information
and requires unique team names across all states, including disbanded teams.

Migration 0005 creates the demo provisioner, links existing demo sets and
adds durable scheduling and lifecycle fields. Historical grants are preserved
without scheduling a new apply. Downgrade requires an empty work queue.

Migration 0006 records set removal requests and prevents database cascades
from discarding grants before driver cleanup. Finish any pending set
removals before downgrading.

Migration 0007 adds Null and binds previously unassigned sets to it. Existing
demo bindings are preserved. Downgrading requires the original demo target
at ID 1 and no demo sets using Null.

Migration 0008 adds membership ownership and named set and grant bindings.
Existing grants have no dependencies. Before downgrading, remove dependent
sets and release student and membership demo grants.

Migration 0015 adds nullable team size overrides. Existing teams inherit
both course limits. Downgrade requires clearing the overrides on current teams
and discards overrides on disbanded teams.

Migration 0014 fills missing resource set names in ID order, preserving
existing names, and requires a name for every set.

Migration 0013 adds an optional clear-text enrollment password. Existing
courses keep their previous scheduling rules.

Migration 0012 adds optional resource set names unique within each course.

Migration 0011 adds a Transit-encrypted certificate cache keyed by set and student.
Downgrading drops the cache. Remove certificate sets before downgrading so the old API does not inherit unsupported grants.

Migration 0010 adds encrypted grant output. Downgrading requires removal of encrypted grants and provisioners. See [OpenBao Transit](deploy/kustomize/README.md#openbao-transit) for setup.

Migration 0009 adds optional resource set expiration. Existing sets stay open.
Remove sets with deadlines before downgrading to version 8.

Old resources have no recorded owner. Their `owner_id` remains NULL (zero in
Go) until ownership can be established. The down migration refuses to discard
known owners and retains the compatibility repairs. Restore the backup if
the exact historical schema is needed. Add new numbered migrations for
future changes and update the application version check and migration tests.

## Keycloak and browser login

Set `KEYCLOAK_URL`, `KEYCLOAK_REALM` (defaults to `mcm`) and
`KEYCLOAK_CLIENT_ID`. Alternatively set `KEYCLOAK_ISSUER_URL` to the full realm
issuer. If the browser uses a different hostname, set `KEYCLOAK_BROWSER_URL`
or `KEYCLOAK_BROWSER_ISSUER_URL`. Register the appropriate `/auth/callback`
and logout redirect URLs in the client.

The deployment mounts the [development realm](deploy/kustomize/base/keycloak-realm.json)
for startup import. Check existing realms separately. Replace development origins before shared use.
Fresh installations require explicit assignment of the first administrator. The realm enables self-registration, email verification
and a default student role. For local mail delivery and existing realms,
follow the [development setup](deploy/kustomize/README.md#registration-and-email-verification).

MCM creates the local profile on first authenticated application access.
Assign the `professor` realm role in Keycloak for teaching access and have
the user sign in again. Professors get only a professor profile on first
access. Admins without that role need no academic profile. Existing student
history is retained on promotion. See [role precedence](ARCHITECTURE.md#identity-and-enrollment).

Browser login uses authorization code flow with PKCE. The HTTP-only
`mcm_access` cookie holds the access token. A separate `mcm_logout_id`
cookie is scoped to the logout path. Sign out via POST to `/auth/logout`. The API also
accepts bearer tokens. Health probes are `/livez` and `/readyz`.

See the [deployment guide](deploy/kustomize/README.md) for Minikube and
production template limitations.

## Managing roles through the MCM API

**Granting `admin` gives full control of the dedicated Keycloak realm.**
Only grant it to trusted infrastructure administrators. After
[one-time setup](deploy/kustomize/README.md#delegated-role-administration),
use an MCM admin session or a fresh MCM access token. The API delegates
each operation to Keycloak under the caller's own identity.

| Request | Result |
| --- | --- |
| `GET /api/users?username=alex` | Exact username lookup with Keycloak UUID, username, effective MCM roles and direct MCM roles |
| `PUT /api/users/{id}/roles/{role}` | Grant `student`, `professor` or `admin`, keeping all other roles |
| `DELETE /api/users/{id}/roles/{role}` | Remove a direct `professor` or `admin` grant |

Use the UUID from the lookup, including for accounts that have never signed
in to MCM. For example, with an MCM admin token in `MCM_TOKEN` and the
trusted API base URL in `MCM_URL`, grant professor access to `alex`.

```sh
user=$(curl -fsSG -H "Authorization: Bearer $MCM_TOKEN" \
  --data-urlencode 'username=alex' "$MCM_URL/api/users")
id=$(printf '%s' "$user" | jq -er '.id')
curl -fsS -X PUT -H "Authorization: Bearer $MCM_TOKEN" \
  "$MCM_URL/api/users/${id:?}/roles/professor"
```

Change `PUT` to `DELETE` to remove that grant. Both operations take no
request body and return HTTP 204 when the requested state is reached.
Repeated calls are safe. Read the user again to verify changes. The
`roles` list includes inherited roles and `direct_roles` lists direct grants.

The default student role is inherited. Granting it does not demote staff.
Remove each staff role separately to restore student access. You cannot
remove your own admin role. A 409 indicates a protected or inherited role.
If both a direct and an inherited grant exist, removal clears the direct
grant and reports the remaining inheritance. Users should sign out and
back in to refresh their roles. Their existing academic records are retained.

A missing or invalid login returns 401, insufficient permission returns
403, an invalid ID or unsupported role returns 400, and an unknown user
returns 404. A 502 indicates a Keycloak request failed. A 503 indicates
role management is unavailable, including in simulated development mode.
