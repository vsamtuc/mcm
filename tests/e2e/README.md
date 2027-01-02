# Deployed course lifecycle test

Run this only on a dedicated test deployment. It creates a course, issues
real Kubernetes client certificates and changes namespace permissions.
The five Keycloak accounts and their CLI sessions survive between runs.
The test never creates accounts or changes user roles.

## Prerequisites

- Deploy MCM with Keycloak, PostgreSQL, OpenBao Transit and the resource worker.
- Configure a healthy `kubernetes-local` provisioner with `approveClientCSRs`
  enabled and a `clientServer` reachable from the test host. MCM needs its
  namespace, CSR and namespaced RBAC permissions.
- Install Go and kubectl on the test host. The kubectl context `mcm` must
  point to the same cluster and be able to read namespaces, Roles and
  RoleBindings. The observer only performs reads.
- Use five distinct test accounts. The `admin` context needs MCM admin
  rights, `professor` needs professor rights without admin, and `student3`,
  `student4` and `student5` need student access without staff roles.
  Context names are local aliases. The test discovers usernames via the API.
  Avoid accounts with unrelated Kubernetes permissions.

## One-time setup

From the repository root, prepare a private CLI home. Skip the copy if
already configured. Check the URLs in the example before signing in.

```sh
make cli
mkdir -m 700 -p "$HOME/.mcm-test"
test -e "$HOME/.mcm-test/config.yaml" || install -m 600 tests/e2e/config.example.yaml "$HOME/.mcm-test/config.yaml"
```

Sign in once per account. Use a fresh private browser session for each
approval to avoid Keycloak silently reusing another account. Check the
dashboard identity after each login. Over SSH, open the verification URL
on a machine that can reach the Keycloak hostname.

```sh
(
  export MCM_HOME="$HOME/.mcm-test"
  unset MCM_TOKEN MCM_DEV_USER MCM_URL MCM_ISSUER MCM_COURSE
  for who in admin professor student3 student4 student5; do
    echo "Sign in as $who"
    bin/mcmctl --context "$who" login --device --offline || exit 1
    bin/mcmctl --context "$who" dashboard || exit 1
  done
)
```

The CLI refreshes offline sessions in this home. Repeat the affected login
if a session expires or is revoked. Keep the directory private and outside
the repository. Tokens are stored in plaintext.

## Run

```sh
MCM_HOME="$HOME/.mcm-test" make test-e2e
```

Set `MCM_E2E_PROVISIONER` to a provisioner name if multiple local
provisioners exist. Set `MCM_E2E_KUBE_CONTEXT` to override the observer
context. The runner requires an explicit absolute test home, rejects
`~/.mcm`, and strips inherited MCM environment overrides from subprocesses.
The regular Go suite validates the generated course fixture offline.

The runner checks all five identities and the provisioner before importing
a uniquely named course. It uses a fresh temporary directory for input
files and keeps student kubeconfigs in memory. It checks enrollment,
unanimous team readiness, explicit grants, pod listing before and after
RoleBindings, replacement of a finalized team member, withdrawal and expiry.
It checks both MCM grants and live Kubernetes objects. Certificate release
does not revoke a downloaded certificate. Access is removed by deleting
bindings. The course sets expire after one hour as a fallback.

## Cleanup and recovery

After import, cleanup runs on success and ordinary test failures. It
checks the course ID, requests release of all grants, waits for grants
and namespaces to disappear, then deletes the course. Each poll has a
two-minute limit and the suite has a twenty-minute timeout. A forced stop,
a failed import response or an unavailable service can leave a course behind.

Use the exact disposable course code printed by the run. Confirm its title
and ID before releasing anything. Run these commands in a dedicated shell
with other MCM environment overrides unset.

```sh
export MCM_HOME="$HOME/.mcm-test"
code=REPLACE_WITH_LOGGED_CODE
bin/mcmctl --context admin --course "$code" course get
bin/mcmctl --context admin --course "$code" resource release-all
bin/mcmctl --context admin --course "$code" resource release-all --yes
bin/mcmctl --context admin --course "$code" resource grants
```

Once the grant list is empty and the test namespaces are gone, run
`bin/mcmctl --context admin --course "$code" course delete --yes`.
