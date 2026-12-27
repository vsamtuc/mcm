# Multiuser Cluster Manager

MCM manages courses, teams and access to shared infrastructure. See
[ARCHITECTURE.md](ARCHITECTURE.md) for the application boundaries, open
enrollment plan and proposed resource drivers.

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
  -d '{"code":"CS101","title":"Introduction","term":"Fall"}' \
  http://localhost:8080/api/courses
curl -fsS -H 'X-MCM-Dev-User: sub=demo&roles=student' \
  http://localhost:8080/api/courses
```

The browser UI supports creating and listing courses and managing instructors.
The JSON API also supports reading, updating and deleting individual courses.
Student enrollment, teams and resources are still under development.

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
**version 2**. The application checks this on startup. Run migrations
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
for startup import. Check existing realms separately. The sample includes a
temporary administrator password and development origins. Replace those
before shared use. Registration and email verification are enabled. SMTP,
student and professor roles, and automatic local profile creation still need
configuration or implementation. Without a local professor profile, an
administrator must assign the primary instructor after course creation.

Browser login uses authorization code flow with PKCE and an HTTP-only
`mcm_session` cookie. Sign out via POST to `/auth/logout`. The API also
accepts bearer tokens. Health probes are `/livez` and `/readyz`.

See the [deployment guide](deploy/kustomize/README.md) for Minikube and
production template limitations.
