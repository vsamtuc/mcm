# Kubernetes deployment

Run commands from the repository root. The manifests use namespace `mcm`.
The development overlay runs PostgreSQL, Keycloak with PostgreSQL storage,
the API and a migration Job. It uses sample credentials and local images.
Keep it isolated from public networks.

## Keycloak upgrades

Both overlays inherit Keycloak 26.8.4 from the base Deployment. Pin future
versions there. The shared mount presents the realm JSON as `mcm-realm.json`
to match the realm name. Keep the ConfigMap key and the container path in
sync if the realm changes. Bootstrap credentials use `KC_BOOTSTRAP_ADMIN_USERNAME`
and `KC_BOOTSTRAP_ADMIN_PASSWORD`. They do not reset existing accounts.

Back up the Keycloak database before applying a version change. The
single-replica Deployment uses Recreate to stop the previous version before
the new server migrates the database. Expect a login interruption. To
roll back a database migration, restore the matching pre-upgrade backup
while the server is stopped. Check readiness and sign in after rollout.

## Inspect without deploying

```sh
kubectl kustomize deploy/kustomize/overlays/dev > /dev/null
kubectl --context=mcm -n mcm apply --dry-run=server -k deploy/kustomize/overlays/dev -o name
kubectl --context=mcm -n mcm get pods
```

The server dry run assumes the namespace already exists. Review the selected
context before applying changes. To use the ingress, enable the Minikube
ingress controller and resolve `mcm.minikube` and `keycloak.mcm.minikube`
to its address.

## Minikube

Check the [database upgrade notes](../../README.md#database-migrations)
and back up an existing database first. Build and load both local images
into the Minikube profile used by the `mcm` context.

```sh
make dev-build
make minikube-load
minikube image ls --format table | grep mcm
docker image ls vsam/mcm
docker image ls vsam/mcm-migrate
```

Verify that the image IDs match. The load target streams the current Docker
images to the active Minikube profile to avoid stale cached tags.

For a new installation, run `make dev-apply`. The migration Job and API
start independently. The API can restart until PostgreSQL, the schema and
Keycloak are ready. Check the Job before its five-minute cleanup window.

```sh
kubectl --context=mcm -n mcm wait --for=condition=complete --timeout=120s job/mcm-migrate
kubectl --context=mcm -n mcm rollout status deployment/mcm-api
```

For an existing installation, ensure no migration is running. Run
`make dev-migrate` to replace the Job and wait for completion. Apply updated
manifests with `make dev-apply`. Reapplying a completed Job alone does not
rerun it. When reusing the same image tag, restart the API deployment after
loading the new image so pods pick up the new binary.

```sh
kubectl --context=mcm -n mcm rollout restart deployment/mcm-api
kubectl --context=mcm -n mcm rollout status deployment/mcm-api
```

## Registration and email verification

Use the isolated development cluster with the `mcm` kubectl context. For a
previous installation, first deploy the local mail catcher. Once Keycloak
is ready, run the setup script from the repository root with Bash, kubectl
and jq. It uses the development pod's administrator configuration.
**Review existing admin assignments first.** The script grants all current
and future MCM admins full control of this realm. See
[delegated role administration](#delegated-role-administration).

```sh
kubectl --context=mcm -n mcm apply -f deploy/kustomize/overlays/dev/mailpit.yaml
scripts/configure-dev-realm.sh
kubectl --context=mcm -n mcm port-forward deployment/mcm-mailpit 8025:8025
```

The script updates the existing `mcm` realm in place. It enables registration
and email verification, assigns the default student role, creates missing
roles and token mappers, and sets the MCM client's two development logout
URLs. It configures Mailpit when no SMTP host is set. Back up the realm
first if it contains custom settings. Existing mappers with matching names
are left alone.

1. Open [MCM](http://mcm.minikube/) and choose **Register** on the
   Keycloak sign-in page. Use a disposable address such as
   `student1@example.invalid` when Mailpit is configured.
2. Open [Mailpit](http://127.0.0.1:8025/) and follow the verification link in
   the same browser. Complete the password setup prompt if shown. Mailpit captures messages locally. Anyone with access
   to this mailbox can see verification and password reset links. Keep the
   port forward on loopback and stop it when done.
3. Confirm **Enroll** appears. Sign out, assign the `professor` realm role
   through the Keycloak admin console and sign back in to see **Courses**.

Mailpit uses ephemeral storage and is only included in the development
overlay. Configure real SMTP separately for other environments.

## Production template

The production overlay is a starting point. It expects cert-manager, ingress,
a storage class and externally managed `postgres-superuser`, `mcm-db-secret`,
`keycloak-db-secret` and `keycloak-admin` secrets. Replace the sample database
bootstrap SQL, registry, DNS, issuer, Keycloak settings
and redirect origins before use. The ingress terminates TLS and must overwrite forwarded headers.
Keycloak accepts HTTP from the ingress. Restrict direct access to that port.
The API pods must resolve and trust the public HTTPS issuer at
`https://auth.mcm.example.com`. Update the hostname in both production
deployment patches together with the ingress and client redirects. Kustomize leaves `${GIT_SHA}` literal, so substitute a real image tag
in both production overlays before applying them. The production migration
Job is separate under `jobs/migrate/overlays/prod`. Run it before rolling out
the matching API. Never rely on the Makefile's default development context
for production.

## Delegated role administration

Use a dedicated realm. For new installations the bundled realm defines
`admin` as a composite containing `realm-management:realm-admin`. It includes
no preconfigured administrator user or password. Have a trusted operator
register and verify their account. A Keycloak administrator must grant the
first operator the `admin` realm role through **Users → Role mapping**.
Keep master realm recovery access independent of MCM.

For existing realms, review all direct, inherited and group-based assignments
of `admin` before adding the composite. In development the setup script above
applies the composite and assigns the built-in `kc-admin-api` default scope
to the MCM client. In other environments configure the same settings and
ensure the client can receive realm management roles. Include the MCM
audience and the built-in roles scope. Keycloak 26.8 checks both the Admin
REST API audience and `kc-admin-api`. In Minikube, token exchange and
delegated requests use the public Keycloak Host over the internal service
connection. Use a single public HTTPS issuer in production.

Deploy the updated API, sign in again, and verify lookup, grant and removal
through the [MCM API](../../README.md#managing-roles-through-the-mcm-api).
After verifying delegation, retire the former `mcm-role-manager` client and
its matching Kubernetes Secret if migrating from the service-account setup.
No Keycloak management secret belongs in the API deployment.

## CLI login

The realm import enables the OAuth 2.0 Device Authorization Grant and includes the exact redirect URI
`http://127.0.0.1:8765/callback` for the public MCM client. For an existing
local Minikube realm run `scripts/configure-dev-cli.sh` from the repository
root. It uses kubectl and jq to enable device login and append the URI if
missing. It preserves the existing browser redirects. This step does not require restarting Keycloak.

For a separately managed realm, add the same loopback URI to the MCM
client's valid redirects. Enable the OAuth 2.0 Device Authorization Grant
on that client for `mcmctl login --device`. Keep authorization code flow
and PKCE S256 enabled. Use the public HTTPS realm and MCM URLs for shared deployments.
The callback listens only on the workstation running the CLI. See the
[CLI guide](../../cmd/mcmctl/README.md) for examples.
