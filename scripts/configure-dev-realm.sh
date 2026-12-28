#!/usr/bin/env bash
# Reconcile the MCM dev realm in place. Never replace an existing SMTP server.
set -euo pipefail
cd "$(dirname "$0")/.."
realm=deploy/kustomize/base/keycloak-realm.json
k=(kubectl --context=mcm -n mcm)
"${k[@]}" rollout status deployment/mcm-mailpit --timeout=90s
"${k[@]}" exec deployment/mcm-keycloak -- sh -ec '
cfg=$(mktemp)
trap "rm -f $cfg" EXIT
kc() { /opt/keycloak/bin/kcadm.sh "$@" --config "$cfg"; }
kc config credentials --server http://localhost:8080 --realm master \
  --user "$KC_BOOTSTRAP_ADMIN_USERNAME" --password "$KC_BOOTSTRAP_ADMIN_PASSWORD"
client=$(kc get clients -r mcm -q clientId=mcm --fields id --format csv --noquotes)
scope=$(kc get client-scopes -r mcm --fields name,id --format csv --noquotes | grep "kc-admin-api" | tr "," "\n" | grep -v "^kc-admin-api$")
test "${#client}" = 36
test "${#scope}" = 36
kc update "clients/$client/default-client-scopes/$scope" -r mcm -n
kc update "clients/$client" -r mcm -s "attributes.\"post.logout.redirect.uris\"=$1"
shift
roles=$(kc get roles -r mcm --fields name --format csv --noquotes)
for role in student professor admin; do
  if ! echo "$roles" | grep -Fxq "$role"; then
    kc create roles -r mcm -s name="$role"
  fi
done
kc add-roles -r mcm --rname default-roles-mcm --rolename student
# This gives every MCM admin full control of this dedicated realm.
kc add-roles -r mcm --rname admin --cclientid realm-management --rolename realm-admin
path=clients/$client/protocol-mappers/models
names=$(kc get "$path" -r mcm --fields name --format csv --noquotes)
for mapper in "$@"; do
  name=${mapper%%:*}
  if ! echo "$names" | grep -Fxq "$name"; then
    echo "${mapper#*:}" | kc create "$path" -r mcm -f -
  fi
done
smtp=$(kc get realms/mcm | sed -n "/\"smtpServer\" *: *{/,/}/p")
if ! echo "$smtp" | grep -q "\"host\""; then
  kc update realms/mcm -s smtpServer.host=mcm-mailpit -s smtpServer.port=1025 \
    -s smtpServer.from=noreply@mcm.example.invalid
fi
kc update realms/mcm -s registrationAllowed=true -s verifyEmail=true
' sh "$(jq -er '.clients[0].attributes["post.logout.redirect.uris"]' "$realm")" \
     "$(jq -er '.clients[0].protocolMappers[0] | .name + ":" + tojson' "$realm")" \
     "$(jq -er '.clients[0].protocolMappers[1] | .name + ":" + tojson' "$realm")"
