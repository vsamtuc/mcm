# Multiuser Cluster Manager

MCM manages courses, teams and access to shared infrastructure. See
[ARCHITECTURE.md](ARCHITECTURE.md) for the application boundaries, open
enrollment and proposed resource drivers.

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
Run `bin/mcmctl help` for all commands.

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
Closed courses stay on enrolled students' dashboards. Staff can still adjust
the roster.

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/courses` | Create with code, title, term and RFC 3339 `add_drop_deadline` |
| PUT | `/api/courses/{id}` | Change supplied fields, including `active` and `add_drop_deadline` |
| GET | `/api/me` | Read my username, roles, academic ID if assigned, and dashboard courses |
| GET | `/api/me/available-courses` | List open courses I can still join |
| GET | `/api/me/courses` | List my enrollments |
| PUT or DELETE | `/api/me/courses/{id}` | Enroll or withdraw as the signed-in student |
| GET | `/api/courses/{id}/students` | View the roster as a course manager |
| PUT or DELETE | `/api/courses/{id}/students/{studentID}` | Add or remove a student as a course manager |

## Checks

```sh
go vet ./...
go test -short -race ./...  # skips PostgreSQL
go test -race ./...         # requires Docker for Testcontainers
```

`bash scripts/dev.sh` also formats Go files before running vet and the full
race suite. The PostgreSQL tests use disposable databases, including a
historical schema fixture from commit `d5c9da7`.

## Database migrations

Outside development mode, MCM requires `DATABASE_URL` and a clean schema at
**version 3**. The application checks this on startup. Run migrations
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
