# MCM architecture

MCM manages access to shared infrastructure through courses, enrollments and
teams. A course can offer several kinds of resource. For example, each team
could receive a Kubernetes namespace and each student a storage bucket.

## Runtime and dependencies

```text
Browser, mcmctl or other API client
    → net/http + authentication middleware
    → application service
    → store interface → PostgreSQL or development memory store
```

- [cmd/mcm](cmd/mcm/main.go) configures the HTTP server and authentication.
  [internal/app](internal/app/app.go) owns database startup, schema readiness,
  service construction and shutdown.
- [HTTP handlers](internal/transport/http) render embedded HTML templates or
  return JSON. Both call the same [application interface](pkg/application/service.go).
- [mcmctl](cmd/mcmctl) uses the JSON API. It signs in through Keycloak
  using the authorization code or device authorization flow with PKCE.
  Both use the same local session. Scripts can supply a bearer token. The
  server resolves the caller and enforces the same permissions for both
  clients. When adding a user workflow, expose the service operation in
  the API, UI and CLI and test the commands against the HTTP handlers.
- [The service](internal/service/service.go) applies authorization and business
  rules. Hiding an action in a template is insufficient. Every operation must
  check the caller and the affected course or owner before changing state.
- [Domain types](pkg/course) and [resource types](pkg/resource) are independent
  of HTTP and SQL. [Store interfaces](pkg/store/store.go) isolate persistence.
  PostgreSQL is the durable store. Development mode uses process-local memory
  and simulated identities. See [local setup](README.md#local-development).

## Identity and enrollment

Keycloak owns registration, credential recovery and authentication. The
browser uses authorization code flow with PKCE. The API also accepts bearer
tokens. The application receives the authenticated subject and roles through
the request context. In the configured single realm, the subject links to
`keycloak_id`. Email addresses and display names can change.

Keycloak verifies the registration email before issuing a session. The
development realm grants `student` by default. Administrators assign
`professor` and `admin` explicitly. MCM trusts realm roles and roles scoped
to its own client. Both browser sessions and bearer requests use verified
access tokens issued to the MCM client with the MCM audience. Browser
login verifies that the access and ID tokens share a subject and issuer.
Only the logout endpoint receives the ID token cookie.

On authenticated application requests, the service ensures a profile exists
before dispatching the handler. Health probes and authentication routes
bypass this step. Both stores use the subject as the identity key. PostgreSQL
uses a unique constraint to handle concurrent first requests. The initial
username falls back to the subject. Later logins preserve local profile data.

| Roles on the current token | Profile created if missing | Navigation |
| --- | --- | --- |
| Professor, with or without other roles | Professor | Courses |
| Admin without professor, including inherited student | None | Courses |
| Student without staff roles | Student | Enroll |
| No matching role | None | Dashboard |

Staff roles take precedence over student access. Promotion preserves the old
student record and enrollment history. A stored profile by itself grants no
privileges. After a role change, sign in again to get a new token.

### Infrastructure administrators and delegated access

Each installation owns a dedicated Keycloak realm. MCM administrators are
trusted infrastructure administrators. The realm role `admin` includes the
`realm-admin` client role of `realm-management`. This grants full control of
users, clients, roles and authentication policies in the dedicated realm,
including direct access to its Keycloak console. The master realm remains
independently administered. Reserve this role for infrastructure operators.
A future academic manager role should have a separate permission set.

The [role service](internal/service/roles.go) checks the authenticated
administrator and limits MCM API changes to the three application roles.
The [Keycloak adapter](internal/auth/keycloak/directory.go) sends the caller's
verified access token directly to the configured realm's Admin REST API.
The credential is bound to the verified subject in the request context,
outside the serializable user model. There is no shared service identity.
Keycloak can attribute administrative operations to the individual caller.

The adapter rechecks the caller's current admin mapping for each role
operation. After revocation MCM denies further role administration even
with an old session. Other endpoints and direct calls to Keycloak may
continue to honor issued tokens until expiry. The MCM self-demotion check
and role allowlist constrain only the MCM API. A realm administrator can
also operate directly through Keycloak.

Grants are additive. Removal targets one direct staff role at a time.
Inherited student access survives staff changes. The service logs the
actor, target, requested role, operation and outcome without credentials.

### Course access

A professor's role permits course creation. Course management also requires
a primary instructor assignment to the specific course. Administrators can manage all courses.
Professors creating courses become primary instructors by default. Course
managers can view rosters and add or remove students even outside the
self-enrollment period. Student access uses the authenticated subject and
requires an active course and a time strictly before its mandatory add/drop
deadline for both enrollment and withdrawal. The store checks this rule
while holding the course lock through the membership change. Closing a
course preserves enrollments. The dashboard lists managed courses for
staff and current memberships for students.

Keep eligibility in the service so a course code, email whitelist or external
vetting service can be introduced later. No such vetting is required today.

### Team membership

The service resolves an enrolled student or a course manager. Primary
instructors and administrators can manage all teams in their course.
Students see their own team and their invitations. Managers see previous
teams and unassigned students too.

The [team transition rules](pkg/course/team.go) run under the course lock in
both stores. Student changes require an active course before its optional
formation deadline. Each addition requires current enrollment, no other
current team in the course and a free place. PostgreSQL records invitations
in `team_change_requests` with request type `invite`, the sender as
`requested_by_id`, and the recipient's `student_id` in the payload.

| State | Transitions |
| --- | --- |
| `forming` | Unanimous readiness finalizes under `student` or submits under `approval`. Only managers assemble teams under `instructor`. Managers can finalize eligible teams directly. |
| `pending` | Approval finalizes. Rejection or a manager membership change resets to forming. |
| `finalized` | Managers can change membership within size bounds. No reopening. |
| `disbanded` | Terminal. Members remain in history and can join other teams. |

Any current team can be disbanded after release of its resources. No timer
changes team status. Membership changes clear consent, tracked through
`team_memberships.ready_at`. An atomic replacement handles fixed-size teams.
Finalized teams retain their resource identity through instructor changes.
Acquisition and disbandment use the same course lock. The member must
explicitly request each allocation. Future drivers must reconcile external
access when membership changes.

## Resources and drivers

| Concept | Meaning | Example |
| --- | --- | --- |
| Resource class | A versioned type supported by a driver | DNS record |
| Resource set | One course's configuration for a class and owner type | One name per team under a course domain |
| Resource | An instance belonging to an owner in that set | A single team's DNS record |

The set supplies the owner type. An owner ID alone is ambiguous because
student, team and course IDs can overlap. A student in a team needs a
membership identity. Define its lifecycle on team changes before enabling
that allocation mode. A student can allocate a team resource only when enrolled and assigned to
exactly one finalized team in the course. Release is restricted to managers.
The JSON `spec` holds desired configuration and
`status` holds observed state. Treat both as driver-specific data.

### Planned driver boundary

MCM will select an **in-process driver** for each resource class. At startup
drivers declare supported classes and versions. MCM should synchronize these
with persisted classes without changing existing IDs. Clients discover
classes through the listing API. The initial implementation can register Go
packages at startup. There is no driver registry or provisioning loop yet.

1. The service checks the caller, course, membership and requested ownership.
2. The driver validates the set and instance specifications for its class.
3. MCM persists the request. The driver creates or reconciles the external
   object and reports status. Use a stable resource identity so retries do
   not duplicate infrastructure.
4. For release, retain enough state to retry cleanup until the driver confirms
   deletion. Course and team deletion must account for pending cleanup.

A driver can call a provider API directly, manage local state or delegate to
a Kubernetes operator. Kubernetes is also a deployment option for MCM itself.
These are independent decisions. Start with a test driver before choosing
the first provider. Retry scheduling, credential handling and the precise Go
interface remain open.

Today the resource service manages database records only. Deleting a record
does not clean up external infrastructure. Keep resource operations internal
until caller-specific access, owner validation and cleanup are complete.

## Persistence and deployment

The application checks the exact clean migration version at startup. A
separate migration job owns schema changes. Add numbered migrations and
test upgrades against existing data. Never assume a historical version 1
database matches today's initial SQL. See the [migration notes](README.md#database-migrations).

The [Kustomize overlays](deploy/kustomize) deploy the API, PostgreSQL and
Keycloak. The development overlay uses real authentication and persistence.
It is distinct from running the binary with `MCM_DEVEL_MODE=1`.
