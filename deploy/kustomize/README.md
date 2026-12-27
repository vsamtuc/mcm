# Kubernetes deployment

Run commands from the repository root. The manifests use namespace `mcm`.
The development overlay runs PostgreSQL, Keycloak with PostgreSQL storage,
the API and a migration Job. It uses sample credentials and local images.
Keep it isolated from public networks.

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

## Production template

The production overlay is a starting point. It expects cert-manager, ingress,
a storage class and externally managed `postgres-superuser`, `mcm-db-secret`,
`keycloak-db-secret` and `keycloak-admin` secrets. Replace the sample database
bootstrap SQL and realm credentials, registry, DNS, issuer, Keycloak settings
and redirect origins before use. Verify the Keycloak flags against the target
image. Kustomize leaves `${GIT_SHA}` literal, so substitute a real image tag
in both production overlays before applying them. The production migration
Job is separate under `jobs/migrate/overlays/prod`. Run it before rolling out
the matching API. Never rely on the Makefile's default development context
for production.
