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

For `mcmctl login --offline`, check the `mcm` client in both development and
production. The shared realm import includes `offline_access` as an optional
client scope. Verify that the default realm role includes the `offline_access`
realm role and the client can use it. Check effective roles for existing
accounts, especially on upgraded realms. When importing users explicitly,
include `default-roles-mcm` in their realm roles or grant `offline_access`
separately. The CLI rejects a response without
the requested offline scope or refresh token. Keep direct access grants disabled.

Review **Offline Session Idle** and **Offline Session Max Limited** in
Keycloak's session settings. The former limits inactivity. Enabling the
latter allows a fixed lifetime even with regular use. See
[Keycloak offline access](https://www.keycloak.org/docs/latest/server_admin/#_offline-access).

## OpenBao Transit

### Install the bundled service

Both API overlays support the [OpenBao microservice](openbao/server.yaml).
It is installed separately so that ordinary builds and application rollouts
never generate a new seal. No OpenBao ingress or volume is required. A
single replica uses the existing PostgreSQL server with a separate
`openbao` database owned by `mcm_bao`. MCM and Keycloak retain their own
databases. Workloads without Transit configuration can still run public
demo grants.

The installer targets the bundled PostgreSQL deployment in namespace
`mcm`. Start PostgreSQL first. Use Bash, kubectl with Kustomize, jq,
OpenSSL, flock, GNU coreutils and Python 3 with cryptography. The operator
needs access to deploy resources, execute commands in the database and
OpenBao pods and read the cluster's public service account signing keys.
Use the normal migration workflow for schema 11 and deploy the API
overlay with its dedicated service account.

```sh
make openbao-install K8S_CONTEXT=mcm
kubectl --context=mcm -n mcm rollout restart deployment/mcm-api
kubectl --context=mcm -n mcm rollout status deployment/mcm-api
kubectl --context=mcm -n mcm exec deployment/mcm-openbao -- bao status
```

On first installation the script creates a private directory at
`$HOME/.mcm/openbao-<context>`. Override `BAO_STATE` with an absolute,
previously unused path outside the repository. OpenSSL generates a random
32-byte seal once. Kustomize packages it as the immutable
`mcm-openbao-seal` Secret and creates separate database and TLS Secrets.
Reruns check the original key and reuse it. Do not print the rendered
private Kustomization, commit the directory or pass it to CI as an artifact.
Protect Secret access, pod creation, workload edits and exec permissions
in this namespace. Enable encryption of Kubernetes Secrets at rest.

The installer enables Transit, creates key `mcm`, sets policy and revokes
the bootstrap root token. If interrupted before revocation, secure the
temporary `init.json` as a root credential and resume with the same state
directory. After initialization the three recovery shares are separate
files. Distribute these to independent custodians and remove the local
copies once verified. Two shares are needed for administrative recovery.
Do not store the shares and database backup together.

The API exchanges its ten-minute projected service account JWT for a
five-minute OpenBao token. The role binds issuer, audience `mcm-openbao`
and subject `system:serviceaccount:mcm:mcm-api`. No cluster role or stored
OpenBao client token is needed. The JWT backend uses a snapshot of the
cluster's public RSA signing keys. Before replacing those keys, have an
OpenBao operator update `auth/jwt/config` with the old and new public keys
using [bao-jwt.py](../../scripts/bao-jwt.py). Update the issuer and public
keys when restoring to a different cluster.

The bundled installer uses the development PostgreSQL connection without
TLS and a self-signed HTTPS certificate trusted only by the Transit client.
For production use verified PostgreSQL TLS, a managed certificate and
secure recovery custody. The generated certificate expires after 365 days.
Renew before expiry by replacing `tls.crt` and `tls.key` in the protected
directory with a matching pair covering the service DNS and 127.0.0.1.
Reapply the private Kustomization using server-side apply and restart
OpenBao and the API. Leave `seal.key` untouched.

### Backup and restore

Back up both `mcm` and `openbao` in PostgreSQL. Quiesce writes and key
rotation for consistent logical backups, or use a consistent physical backup
of the PostgreSQL cluster. Preserve database ownership and role credentials
or recreate them on restore. Include Keycloak for a complete site restore.
Store the original seal key and its ID (`mcm-seal-1`) separately in durable
protected storage. Recovery shares cannot replace the seal. Preserve older
seal keys for matching historical backups when rotating.

For a restore, keep the API and OpenBao stopped, restore PostgreSQL and
recreate the Secrets from the matching protected files. Start OpenBao with
the same seal ID and key. Verify initialized and unsealed status and decrypt
a pre-backup test value before enabling the API. Never initialize an empty
replacement database to recover existing ciphertext. See the upstream
[static seal](https://openbao.org/docs/configuration/seal/static/) and
[PostgreSQL storage](https://openbao.org/docs/configuration/storage/postgresql/)
documentation.

### Alternative external service

Use a durable OpenBao installation, a dedicated key per MCM deployment and
a trusted CA. Enable the Transit engine at `transit/` and create the key
once as an OpenBao operator. For a key called `mcm`, grant the MCM identity
only these capabilities.

```hcl
path "transit/encrypt/mcm" { capabilities = ["update"] }
path "transit/decrypt/mcm" { capabilities = ["update"] }
```

See the [Transit API](https://openbao.org/docs/api/secret/transit/) for
key management. Supply a renewable service token using a token file. MCM
rereads it on each request. The operator or an agent must renew or replace
it. Keep the token out of manifests, logs and command-line arguments.

For Kubernetes, provision the following objects in the MCM namespace
before rolling out the API, substituting the correct context and endpoint.

```sh
kubectl -n mcm create secret generic mcm-transit-auth --from-file=token=/secure/path/to/token
kubectl -n mcm create configmap mcm-transit \
  --from-literal=address=https://bao.example.edu:8200 \
  --from-literal=key=mcm \
  --from-literal=tokenFile=/var/run/mcm/transit/token
kubectl -n mcm rollout restart deployment/mcm-api
```

For direct execution set `MCM_BAO_ADDR`, `MCM_BAO_KEY` and
`MCM_BAO_TOKEN_FILE` together. The endpoint must have a certificate trusted
by the API process. For private CAs, mount a trusted bundle and set
`SSL_CERT_FILE`. Protect traffic between clients and MCM with TLS as well.

PostgreSQL backups contain ciphertext. Back up OpenBao storage and protect
its unseal or recovery material separately. Retain all key versions needed
by live rows and retained backups. Test a restore before retiring keys.
Never connect a persistent MCM database to an ephemeral development key.

## Local Kubernetes provisioner

The API pod receives a projected service account token for the Kubernetes
API and the namespace's `kube-root-ca.crt`. Both standard overlays leave
automatic token mounting disabled. The Kubernetes projection is independent
of the token intended for OpenBao. The local factory requires the in-cluster
API address, token and CA. It never uses a workstation kubeconfig.

On a dedicated Minikube cluster, an operator can opt into namespace
management with the separate RBAC Kustomization.

```sh
kubectl --context=mcm apply -k deploy/kustomize/local-namespace-access
kubectl --context=mcm auth can-i create namespaces --as=system:serviceaccount:mcm:mcm-api
```

This grants **cluster-wide** get, create and delete access to namespaces
to `mcm:mcm-api`. Neither standard overlay grants these privileges. The
driver checks ownership, but Kubernetes RBAC does not restrict this identity
to MCM-created namespaces. Use admission controls or a dedicated target
cluster if this scope is inappropriate.

In **Provisioners**, create a `kubernetes-local` target with configuration
`{}`. The health check verifies API connectivity. The separate RBAC check
above verifies authorization for namespace creation. All local targets use
the same service account. Before withdrawing access or moving the deployment
to a different cluster, release the grants and wait for deletion to finish.
Then remove the binding and role if no longer needed.

```sh
kubectl --context=mcm delete -k deploy/kustomize/local-namespace-access
```

### Student certificate signing

Apply migration 0011 and configure OpenBao Transit. The target cluster must
support the [Kubernetes client signer](https://kubernetes.io/docs/reference/access-authn-authz/certificate-signing-requests/)
and trust its client CA. MCM never needs the CA private key.

For a dedicated local Minikube cluster, the operator can opt in separately
from namespace permissions.

```sh
kubectl --context=mcm apply -k deploy/kustomize/local-certificate-access
```

This grants the API service account cluster-wide CSR creation, inspection,
deletion and approval updates, plus approval for the client signer. **These
permissions can confer cluster administrator access.** Kubernetes RBAC
cannot limit approval to requests created by MCM. The driver checks its own
requests in code. Neither standard overlay grants these permissions.
External targets need equivalent permissions for their bearer identity.

An MCM admin must also enable signing per provisioner. For example, create a
local target with a student-reachable HTTPS API origin covered by the server
certificate. Use the actual cluster address.

```sh
echo '{"approveClientCSRs":true,"clientServer":"https://192.168.49.2:8443"}' |
  mcmctl provisioner create kubernetes-local teaching-certs --spec -
```

For external targets, include the same options alongside the full server,
token and optional certificateAuthority fields. The optional clientServer
only changes the exported kubeconfig. It defaults to MCM's API server
address, which may be internal to the cluster. Use HTTPS for the MCM UI and API.

The driver requests the remaining set lifetime less one minute for signing
latency. Kubernetes requires at least ten minutes. The actual certificate
may expire earlier under cluster policy. The grant is released on actual
expiry. Reserve the `mcm:` username prefix across trusted issuers.

Release certificate grants before removing CSR permissions so cleanup can
finish. To remove the local opt-in, run
`kubectl --context=mcm delete -k deploy/kustomize/local-certificate-access`.

### Namespaced RBAC

On a dedicated teaching cluster, the operator can grant the MCM API
permission to manage Roles and RoleBindings across namespaces.

```sh
kubectl --context=mcm apply -k deploy/kustomize/local-rbac-access
```

This opt-in supplements namespace and certificate permissions. It grants
get, create and delete on Roles and RoleBindings, plus `escalate` and
`bind` on Roles. These [Kubernetes permissions](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#privilege-escalation-prevention-and-bootstrapping)
allow arbitrary namespaced rules, including permissions the API would
otherwise lack. Kubernetes cannot restrict these grants to MCM-owned
namespaces using this ClusterRole. Trust course managers to define rules
and use a dedicated cluster. Neither standard overlay includes this opt-in.

External targets need equivalent object operations. Without `escalate`
or `bind`, Kubernetes checks whether the acting identity already has
the requested permissions. Release bindings and Roles before withdrawing
access with `kubectl --context=mcm delete -k deploy/kustomize/local-rbac-access`.
