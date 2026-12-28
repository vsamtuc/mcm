#!/usr/bin/env bash
# Add the CLI redirect and device grant to an existing local MCM client.
set -euo pipefail
k=(kubectl --context=mcm -n mcm exec deployment/mcm-keycloak -- sh -ec)
admin='
cfg=$(mktemp)
trap "rm -f $cfg" EXIT
kc() { /opt/keycloak/bin/kcadm.sh "$@" --config "$cfg"; }
kc config credentials --server http://localhost:8080 --realm master \
  --user "$KC_BOOTSTRAP_ADMIN_USERNAME" --password "$KC_BOOTSTRAP_ADMIN_PASSWORD"
'
client=$("${k[@]}" "$admin"'
kc get clients -r mcm -q clientId=mcm
' | jq -ce 'map(select(.clientId=="mcm")) | select(length==1) | .[0]')
callback=http://127.0.0.1:8765/callback
if jq -e --arg uri "$callback" '(.redirectUris | index($uri)) and .attributes["oauth2.device.authorization.grant.enabled"] == "true"' <<<"$client" >/dev/null; then
  echo "CLI callback and device login already configured"
  exit 0
fi
id=$(jq -er '.id' <<<"$client")
uris=$(jq -ce --arg uri "$callback" '.redirectUris | if index($uri) then . else . + [$uri] end' <<<"$client")
"${k[@]}" "$admin"'
kc update "clients/$1" -r mcm -s "redirectUris=$2" -s "attributes.\"oauth2.device.authorization.grant.enabled\"=true"
' sh "$id" "$uris"
echo "Configured $callback and device login"
