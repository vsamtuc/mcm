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
  Both support opt-in Keycloak offline access. Named contexts select a
  server and local credential. The CLI locks each credential during refresh
  and keeps tokens separate from the context configuration. Without a
  configuration it retains the single session. Scripts can supply a bearer token. The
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

Open enrollment is the default. Primary instructors and administrators can
set, rotate, reveal or remove a shared course password. PostgreSQL stores
it as clear text to allow instructors to retrieve and distribute it.
Ordinary course responses expose only `password_required`. Manager-only
exports include `spec.enrollment_password` so imports retain the policy.
Password reveals and course exports use `Cache-Control: no-store`.
The stores verify the current password
under the course lock when students enroll. A failed attempt returns 403
without changing membership or locking the student out. A student who
withdraws needs the current password to rejoin. Staff roster changes
and withdrawals bypass password checks. Keycloak login stays independent
of these course-specific rules.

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
Accepting an invitation marks it `accepted` and all other pending offers
to that student in the same course `declined` in one transaction. Each
decision records `reviewed_at`. An inviting team's cancellation is recorded
as `cancelled`. Leaving a team never restores an invitation.

| State | Transitions |
| --- | --- |
| `forming` | Unanimous readiness finalizes under `student` or submits under `approval`. Only managers assemble teams under `instructor`. Managers can finalize eligible teams directly. |
| `pending` | Approval finalizes. Rejection or a manager membership change resets to forming. |
| `finalized` | Managers can change membership within size bounds. No reopening. |
| `disbanded` | Terminal. Members remain in history and can join other teams. |

Each team inherits the current course minimum and maximum independently
unless a manager sets a team override. Managers can edit either limit
after the formation deadline. Course and team updates validate the resulting
ranges under the course lock. The minimum must be positive and cannot exceed
the maximum. Only forming teams may be below their minimum. Disbanded teams
are excluded from validation.

Changes to the effective minimum clear readiness on unfinished teams and
return pending teams to forming. A change to the course formation policy
does the same for all unfinished teams. A maximum change alone preserves
readiness. Finalized teams stay finalized.

Any current team can be disbanded after release of its resources. No timer
changes team status. Membership changes clear consent, tracked through
`team_memberships.ready_at`. An atomic replacement handles fixed-size teams.
Finalized teams retain their resource identity through instructor changes.
Acquisition and disbandment use the same course lock. The member must
explicitly request each allocation. Future drivers must reconcile external
access when membership changes.

## Resources and drivers

MCM automates repeated grants to students and teams. Infrastructure
administrators set up the underlying services independently. For example,
an administrator supplies a PostgreSQL server and MCM grants each team a
database on that server.

The following sections describe the agreed design. See
[Current implementation](#current-implementation) for what works today.

### Types and responsibilities

| Concept | Responsibility | Example |
| --- | --- | --- |
| Provisioner type | Defines the connection configuration that compatible drivers understand | Kubernetes |
| Provisioner | Identifies an existing target and how MCM authenticates to it | Teaching cluster |
| Resource class | Names and versions a kind of grant | Kubernetes namespace v1 |
| Driver | Implements a resource class for compatible provisioner types | Go code that renders, applies and deletes namespace manifests |
| Resource set | Defines what a course offers, to which owner type, through which class and provisioner | A namespace per finalized team |
| Resource | Records one grant to a specific owner in a set | Team 17's namespace |

Administrators manage provisioners independently of courses. Several courses
can share a provisioner. Namespace, volume claim and network policy drivers
can all use the same Kubernetes provisioner. A driver can also work with
several clusters. Deleting a course leaves the provisioner and its underlying
infrastructure intact.

A provisioner's JSON configuration is sensitive. MCM encrypts it with OpenBao Transit.
Permission to select a provisioner for a course does not grant access to its
credentials. Keep credentials out of generated resource specifications,
client-visible status, logs and errors.

### From set configuration to a grant

A course manager supplies a JSON object as the resource set's `spec`.
It seeds individual grants. The set has no independent provisioning lifecycle
and needs no `status`.

On explicit acquisition, MCM checks eligibility and supplies the driver
with the set spec and the relevant course, student and team information.
The driver generates the resource's `spec`, a JSON object that MCM persists
with the grant. The driver reports the outcome in a separate JSON
`status` object.

For example, a namespace set might supply `{"prefix":"lab1"}`. For team
`dragons` in CS101, the driver can generate the name `cs101-lab1-t-dragons`,
render a manifest
from a template and apply it to the selected cluster. Once the object exists
in the Kubernetes API, the driver can report `{"phase":"Applied"}`.
Other drivers can use their provider's API directly.

### Confidential resource output

A third JSON object, `secrets`, holds private driver output such as a generated
password. The registry validates it against the class's secrets schema. The
worker encrypts it via [OpenBao Transit](internal/transit/client.go) before
saving ciphertext and status together in PostgreSQL. The driver receives its
own previous secret on subsequent operations. A nil output preserves it.
Named dependencies expose spec and status without decrypted credentials.
Never put private values in spec, status, logs or errors.

The [OpenBao service](deploy/kustomize/openbao) stores its keyring and
policies in a dedicated PostgreSQL database. The static seal key is mounted
only in OpenBao. The API authenticates with its projected Kubernetes identity
and receives a short-lived token scoped to encrypt and decrypt with the MCM
key. PostgreSQL backups require a separate copy of the static seal key.

Transit also protects new and updated provisioner specs. Null has no credentials.
Existing demo settings are public and remain readable. A deployment without
Transit can run the public demo. It rejects sets that require credentials.
An unavailable key or invalid ciphertext prevents disclosure. Workers retry
failed operations. Drivers must tolerate failure between an external change
and saving the result. For a password needed to create an external account,
return the generated secret in an incomplete step first. Use the persisted
value on the next step so retries cannot lose a one-time password.

Only a dedicated POST reveals a grant's secrets. The caller must be the
enrolled owner, a current member for a shared team grant, a primary course
instructor or an MCM admin. Personal Kubernetes credentials exclude instructors
unless they also hold the MCM admin role. Membership grants belong to one student.
MCM rechecks access after decryption, records the actor and grant ID, and
disables response caching. Only active, unexpired grants with no pending
release qualify. Deactivation alone preserves access. A former team member
can retain a previously copied password. Providers must rotate or revoke
shared credentials when that risk matters.

Deleting the grant removes its ciphertext from the live database. Restoring
a backup requires the corresponding OpenBao key versions and recovery
material. See [deployment guidance](deploy/kustomize/README.md#openbao-transit).

### JSON Schema and validation

JSON Schema Draft 2020-12 is the contract shared by the API, UI and
`mcmctl`. Provisioner types define schemas for their configuration. Resource
drivers publish versioned schemas for set specs, generated resource specs
and status, plus an optional secrets schema. Include field descriptions, constraints and examples.

Prefer generating schemas from annotated Go structs. Driver authors can
extend the generated schema or supply a handwritten one. If descriptions
come from Go source comments, extract them at build time. The server
compiles the schemas with a JSON Schema validator and validates submitted
JSON before decoding it into driver types. Drivers can perform additional
semantic checks. Apply defaults explicitly when needed.

Expose the schemas through the API so the UI can build forms and CLI users
can inspect field documentation, export schemas for an editor, validate
JSON and submit it from files or standard input. The server always
validates submissions, including those checked by a client.

### Editing and transferring definitions

The set editor renders the driver's JSON Schema, including local references
and nested rule lists. Raw JSON and YAML share the same conversion code with
the CLI. Both paths submit an object for driver validation. Expiration,
ownership, provisioners and dependencies remain separate from the driver spec.

Versioned [manifests](pkg/application/manifest.go) describe a Course or a
Provisioner. The API validates the envelope against a generated JSON Schema.
The course service resolves instructor usernames and provisioner names,
orders the resource sets by prerequisite and runs the normal driver and
dependency checks. The store translates temporary IDs to persisted IDs
inside a single transaction. Resource set names are required and unique
within a course. Creation and
renaming serialize on the course lock. The store chooses a free class-based
name when omitted. Renames change only the name and modification time,
preserving the IDs used for dependencies and existing grants.
Exports contain definitions only. Provisioner manifests are admin-only and
the exporter includes only public configuration fields.

### Ownership and dependencies

The driver declares named inputs in `ResourceClass.Dependencies`. Each
input specifies the prerequisite class, exact version, owner type and
whether a set must bind it. A set binds each name to one existing set in
the same course. For example, `{"account":14,"namespace":22}` directs a
membership grant to use a student's account and their team's namespace.
By default sets may have different provisioners. An input can require
the same provisioner ID through `same_provisioner`. An input with variable
ownership uses `owner_by_type` to map each dependent owner type to its
prerequisite owner type. Fixed inputs retain `owner_type`.

| Grant owner | Identity within course | Allowed prerequisite owners |
| --- | --- | --- |
| Student | Student ID | Same student |
| Team | Finalized team ID | Same team |
| StudentInTeam | Student ID and finalized team ID | Same student, same team, same membership |

A shared grant cannot depend on the personal account of whoever requested
it. Every prerequisite set has a limit of one per owner. The dependent set
can allow several grants unless it also serves as a prerequisite. MCM
rejects unknown names, missing required inputs, mismatched types, sets
pending removal and cross-course references. Bindings are immutable. Since
a new set can reference only existing sets, the graph is acyclic by
construction. Class definitions themselves can refer to their own type.

Acquisition is explicit. A course manager can also request a grant for an
enrolled student. MCM resolves the username within the course roster and
keeps the manager as the authenticated caller. The student's identity
determines the grant owner and team. Both paths use the same allocation
logic. Under the course lock, MCM verifies enrollment
and any required finalized membership, resolves each bound input to one
active grant with the correct owner, and saves the exact grant IDs with
the dependent. `BuildSpec` receives the named grant snapshots. On each
`Apply` or `Delete`, the worker reads the same grants by ID, including
their spec and latest driver status. No dependency conveys provisioner
credentials. The public grant view contains IDs, bindings and phase.

Enrolled students can release their own personal and membership grants.
Any current member of a finalized team can release a shared grant. The
store rechecks enrollment, ownership and any required team membership
under the course lock. A grant consumes capacity until cleanup completes.

Ordinary release refuses a grant with dependents. Only course managers
can request a cascade or remove a set. Explicit cascade marks
the entire dependent subtree for deletion atomically. The worker skips
each prerequisite until its last dependent has completed deletion, even
across provisioners, retries and restarts. A grant cascade leaves the
sets available for reacquisition. A set cascade also closes and removes
the dependent sets. Neither follows edges upstream to unrelated prerequisites.

### Grant periods and reclamation

Manual release ends an allocation. An eligible owner can request another
while the grant period remains open. MCM also initiates cleanup when the
grant expires or the owner loses eligibility. Expiration can coincide with
the end of a lab or a course and must work without an active user session.

Inactive courses reject new grants, including requests made on behalf of
students. The store checks this under the course lock. Existing grants
remain visible and eligible for manual release and scheduled expiration.

Deactivation is reversible and does not request deletion. Primary instructors
and admins can separately release all student, team and membership grants
on active or inactive courses. This keeps the sets, dependencies and course
status intact. Deactivate first to prevent new requests during cleanup.

`GET /api/courses/{id}/grants/release-all` returns the count and snapshot
of grants awaiting a release request. POST the same fields with
`"confirm": true` to that URL. The store verifies the exact IDs under the
course lock. A changed inventory returns 409 and requires a fresh preview.
A 202 response means deletion has been queued. Previously requested releases
keep their retry schedules. The worker deletes dependents first.

Managers may set an optional RFC 3339 `expires_at` when creating a resource
set. The UI accepts UTC. The stored deadline is the earliest of that date
and all prerequisite deadlines. It is fixed at creation and applies to
every owner, including delegated acquisitions. Without any such deadline
the set stays open. At the deadline new acquisitions are rejected.

The worker scans for expired grants on startup and during normal queue
processing. It requests deletion of present grants, preserving retries
already in progress. Dependents are deleted first. The deadline starts
cleanup, which can finish later if the provider is unavailable. The set
remains visible until a manager removes it.

| Event | Intended effect |
| --- | --- |
| Grant expires or set is deleted | Stop new acquisitions and reclaim affected allocations. |
| Member leaves or is replaced | Revoke that member's access and release membership-specific grants. Preserve the team's shared grants. |
| Student drops the course | Reclaim their course-specific personal and membership grants and revoke shared access. |
| Team is disbanded | Reclaim the team's grants and those tied to its memberships. |
| Course is deleted | Reclaim all grants in the course before completing deletion. |

Preserve the identities, dependency information and configuration needed
for cleanup until the driver confirms deletion. Database cascades must
never erase that information while cleanup is outstanding.

### Shared asynchronous reconciliation

MCM owns one scheduling engine across resource classes. It persists work,
checks dependencies, schedules expiration and retries, and recovers
interrupted operations after restart. Multiple workers can process
independent grants concurrently. Serialize conflicting operations on the
same grant across replicas and keep provider calls outside database
transactions.

The API records a request before acknowledging it. A worker invokes the
appropriate driver with a stable resource identity, the desired operation,
the resource and its provisioner. The driver performs an idempotent step
and returns status. It can request a later check when an operation is
incomplete. The engine persists the result and schedules any further work.

**For Kubernetes, MCM manages the manifest.** A volume claim is `Applied`
when its object is present in the Kubernetes API. MCM does not wait for
the claim to bind or track volume health. After a successful apply, no
periodic check is required. On release, `DeletionPending` indicates that
deletion has been requested. The driver confirms `Deleted` when the object
is absent, including when a previous attempt already removed it.

New requests, specification changes, eligibility changes and deadlines
trigger work. Drivers that need periodic checks can request them. A driver
with a provider event source can notify the shared scheduler that a
resource needs attention.

### Open policy questions

- Can students supply acquisition parameters? How should changes to a
  set's seed spec propagate to existing grants?

### Current implementation

The [in-process driver registry](internal/driver/registry.go) maps each class
name and version to a Go driver. Startup synchronizes descriptions and
creates missing classes before readiness. Existing IDs and retired versions
are preserved. Ambiguous registrations fail startup. PostgreSQL serializes
class registration across replicas. The discovery API lists supported versions.

The [driver contract](internal/driver/contract.go) requires stateless,
concurrency-safe implementations. `ValidateSet` and `BuildSpec` are pure.
After authorization and capacity checks, the store reserves an ID under
the course lock. The service builds and validates the spec using a snapshot
of the owner and course. For team grants, `TeamInfo.Members` contains
each current member's student ID and username in student ID order. The
snapshot excludes invitations. Later changes to team membership do not
rewrite the generated spec. The transaction persists the grant and schedules
it before any external operation. All retries and deletion use that same
spec and ID.

MCM persists one generic `ProvisionerRecord` containing an ID, name,
type and JSON spec. Each [provisioner factory](internal/driver/provisioner.go)
declares its type and JSON Schema. MCM compiles that schema at startup,
validates configuration and calls the factory's `New` on first use. The
factory owns initialization. A runtime `Provisioner` exposes `ID`, `Name`,
`Type` and `Health`. Its concrete implementation owns transient state.

All compatible drivers in a process share the instance for a given ID.
MCM serializes driver calls, health checks and replacement for that ID.
Provisioners need no internal synchronization. A driver may use the
instance only for the duration of its call. Different provisioners can
run concurrently.

When a name or spec changes, MCM replaces the instance on its next use.
A type change requires a new identity. A provisioner can implement
`io.Closer` to free local resources on replacement or shutdown. Shutdown
drains workers and closes provisioners before closing the database.
Closing a provisioner leaves external infrastructure and grants intact.

The [worker pool](internal/service/worker.go) wakes on local requests and
checks for due work once per second. PostgreSQL workers hold a session
advisory lock per provisioner during each operation, outside transactions.
This requires session affinity. Each worker rereads the desired state
under the lock. A concurrent release increments the grant generation,
so a late apply result cannot cancel deletion. Waiting between steps
holds no provisioner lock.

| Driver outcome | MCM action |
| --- | --- |
| Completed apply | Mark active. Only schedule another check if requested. |
| Incomplete apply or delete | Persist status and retry after the positive delay specified by the driver. |
| Error or invalid result | Preserve the last valid driver status, mark failed and retry after ten seconds. |
| Completed delete | Remove the grant and free capacity. |

Every set references one provisioner. The [Null factory](internal/driver/null.go)
supplies a single read-only instance with ID 0, type `null` and spec `{}`.
A class that needs no external service declares compatibility with `null`.
Omitting the ID selects 0 and goes through the same compatibility checks,
factory and worker path as an explicit selection. Existing demo sets retain
their original binding to ID 1.

Admins manage provisioners and request health checks through the UI,
API or CLI. Course managers see compatible IDs, names and types when
creating a set. A set keeps its binding through final grant deletion.
The database blocks removal of any provisioner still referenced by a set.
Health checks run on demand and have no effect on existing grants.

The [demo driver](internal/driver/demo.go) simulates all three grant types with
either Null or a demo provisioner. Managers configure sets and request release. Outstanding
grants block disbandment and course deletion. MCM exposes the phase and
allocation IDs separately from private driver data. The registry compiles
the driver JSON Schemas at startup and the API exposes them for inspection.

Set removal locks the course, checks the set IDs and total grant count
confirmed by the manager in the UI, and closes the affected sets to new
acquisitions. Existing deletion retries retain their schedules. Empty
sets disappear once their last dependent set is gone. Foreign keys
protect the concrete grants and set references during cleanup.

Removing or replacing a member requests deletion of their membership
grants in the membership transaction. Withdrawal also reclaims personal
grants. Shared grants survive both events. Disbandment and course deletion
require outstanding grants in their respective scopes to be released first.

### Kubernetes namespaces

The [Kubernetes provisioner](internal/driver/kubernetes.go) accepts an HTTPS
API server origin, a bearer token and an optional PEM trust bundle. It rejects
redirects and keeps credentials out of grants. An update can replace the token
and CA but cannot move the target to a different API origin. The operator is
responsible for preserving cluster identity at that address.

The [local factory](internal/driver/kubernetes_local.go) creates the same
runtime client using Kubernetes service discovery, a mounted CA and a short-lived
projected token. The API reads the token again on each request. The OpenBao
identity has a different audience and mount. The local spec defaults to `{}` and accepts public certificate settings.
The local service account token stays in the pod. Outside Kubernetes
the type and course choices disappear. Existing records remain manageable and
fail health checks. Local targets always refer to the current hosting cluster.
Complete cleanup before moving a deployment to another cluster.

The [namespace driver](internal/driver/namespace.go) implements
`kubernetes-namespace v1` for all three owner types. MCM supplies a fresh
claim UUID to deterministic spec generation. The [shared naming package](pkg/naming)
combines the lowercase course code, optional set prefix and owner components
(`t-dragons`, `s-alice` or `t-dragons-s-alice`). Long labels retain owner
markers and fit within 63 characters. External usernames and legacy names
are normalized at allocation time. A name with no usable characters falls
back to the owner type and numeric ID.

Each grant keeps its original name through retries and renames. The store
serializes name selection by resource class because multiple provisioners
can point to one cluster. Persisted `spec.name` values remain reserved until
the grant is deleted. The driver uses the first free suffix starting at
`-2` when the plain name is taken. An unrelated object already in Kubernetes
causes an ownership conflict.

The full UUID is a namespace ownership label. MCM creates a v1 Namespace
and recovers interrupted creates by checking the label on a subsequent GET.
The first successful apply records the Kubernetes UID and reports Applied.
Only the explicitly public status field `public_name` is projected into the
inventory. There is no periodic workload monitoring.

Deletion checks the label and any previously recorded UID, then submits
UID and resourceVersion preconditions to prevent deleting a replacement.
The worker polls until GET returns 404. Ownership mismatches fail closed
and require operator investigation. Finalizers are never forcibly removed.
Releasing a namespace deletes its contents. Access bindings for students
and teams remain separate from namespace creation.

### Student certificate leases

The [credential driver](internal/driver/credentials.go) implements
`kubernetes-credentials v1` for one student per grant, independent of teams.
The set requires `expires_at` and a limit of one per owner. The request names
the user `mcm:<username>` with no organization groups. The username is stable
across grants, sets and courses. A claim UUID identifies the CSR only.

MCM first persists a Transit-encrypted P-256 private key and signed request.
On retry it uses the same CSR bytes and claim. With the provisioner's explicit
opt-in, the [CSR client](internal/driver/csr.go) checks the request bytes,
ownership, signer, usages and lifetime before approving the observed version.
The cluster signs the certificate. MCM verifies the key pair, identity,
client usage and validity before releasing any private output. A set deadline
is an upper bound. The signer may choose a shorter lifetime.

The grant and certificate cache use separate Transit purposes. The cache key
is (resource set ID, student ID). Only complete, unexpired credentials are
reused. Releasing a grant deletes its CSR when present and removes disclosure
through MCM. Reacquisition can reuse the cache. Expiration purges cache entries
and schedules release. Deleting a set cascades to its cache rows.

Kubernetes does not revoke a certificate when its CSR disappears. Credentials
authenticate the same student anywhere that trusts the signing CA. Authorization
is independent. Only the student and MCM admins may retrieve the private key,
even when a course instructor acquires the grant on the student's behalf.

### Kubernetes Roles and RoleBindings

The [RBAC drivers](internal/driver/rbac.go) create namespaced RBAC v1
objects. A Role grant depends on a namespace owned by the same student
or team. Its spec contains the namespace, instructor-supplied name,
policy rules and claim. The supported rule fields are `apiGroups`,
`resources`, `verbs` and optional `resourceNames`.

A personal RoleBinding uses the student's Role. A membership RoleBinding
uses the team's Role. Both bind a single User taken from the student's
credentials spec. All edges require identical provisioner IDs. The driver
checks the parent UID and ownership label and verifies the live Role rules
before binding. The worker needs no private student key to create a binding.

A certificate may expire earlier than its resource set. The expiry scan
follows concrete grant dependencies and schedules affected bindings for
release before the credential grant. Roles and namespaces survive unless
they independently expire or are released. Kubernetes permissions are
additive across bindings for the same username.

## Persistence and deployment

The application checks the exact clean migration version at startup. A
separate migration job owns schema changes. The consolidated baseline
starts at 0015 so existing development databases at that version stay
current. Add numbered migrations for subsequent schema changes, update
the application version check and test upgrades against existing data.
See the [migration notes](README.md#database-migrations).

The [Kustomize overlays](deploy/kustomize) deploy the API, PostgreSQL and
Keycloak. The development overlay uses real authentication and persistence.
It is distinct from running the binary with `MCM_DEVEL_MODE=1`.
