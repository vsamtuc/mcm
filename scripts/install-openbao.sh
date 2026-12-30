#!/usr/bin/env bash
# Bootstrap once per cluster. Never regenerate a seal for existing storage.
set -euo pipefail
umask 077
context=${1:?provide the kubectl context}
state=${2:?provide an absolute private directory outside the repository}
root=$(cd "$(dirname "$0")/.." && pwd)
source_dir="$root/deploy/kustomize/openbao"
k() { kubectl --context="$context" -n mcm "$@"; }
pg() { k exec -i mcm-postgres-0 -- psql -X -qAt -v ON_ERROR_STOP=1 -U postgres -d postgres; }
fail() { echo "$*" >&2; exit 1; }
[[ $state = /* && ! -L $state ]] || fail 'Use an absolute private directory'
case "$(realpath -m "$state")/" in "$root/"*) fail 'Keep keys outside the repository';; esac
for cmd in kubectl openssl jq python3 flock; do command -v "$cmd" >/dev/null; done
python3 -c 'import cryptography'
k get pod mcm-postgres-0 >/dev/null
mkdir -p -m 700 "$(dirname "$state")"
exec 9>>"$state.lock"
flock -n 9 || fail "An installation is already in progress"
existing=$(k get secret mcm-openbao-seal --ignore-not-found -o name)
db=$(pg <<<"SELECT count(*) FROM pg_database WHERE datname='openbao'")
role=$(pg <<<"SELECT count(*) FROM pg_roles WHERE rolname='mcm_bao'")
if [[ ! -d $state ]]; then
  config=$(k get configmap mcm-transit --ignore-not-found -o name)
  [[ -z $config ]] || fail 'Existing Transit settings detected. Check the original installation.'
  [[ -z $existing && $db == 0 && $role == 0 ]] || fail 'Existing OpenBao installation detected. Restore original private directory first.'
  mkdir -p -m 700 "$state"
  openssl rand -out "$state/seal.key" 32
  openssl rand -hex 32 > "$state/password"
  printf 'postgres://mcm_bao:%s@mcm-postgres-hl:5432/openbao?sslmode=disable' "$(cat "$state/password")" > "$state/postgres.url"
  openssl req -x509 -nodes -newkey rsa:3072 -days 365 -subj '/CN=mcm-openbao.mcm.svc' \
    -addext 'subjectAltName=DNS:mcm-openbao.mcm.svc,DNS:mcm-openbao,IP:127.0.0.1' \
    -keyout "$state/tls.key" -out "$state/tls.crt" 2>/dev/null
fi
cd "$state"
[[ -O . && $(stat -c %a .) == 700 && $(cat context 2>/dev/null || echo "$context") == "$context" ]] || fail 'Wrong context or unsafe state directory'
printf '%s\n' "$context" > context
[[ $(wc -c < seal.key) == 32 && -s postgres.url && -s tls.key && -s tls.crt ]] || fail 'Incomplete OpenBao key material'
if [[ -n $existing ]]; then
  k get secret mcm-openbao-seal -o jsonpath='{.data.key}' | base64 -d | cmp -s - seal.key || fail 'Refusing to replace the cluster seal'
fi
if [[ $db == 0 && -e initialized ]]; then fail 'Restore the OpenBao database before restarting'; fi
if [[ $db == 1 ]]; then
  owner=$(pg <<<"SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname='openbao'")
  [[ $owner == mcm_bao ]] || fail 'Unexpected owner of the OpenBao database'
fi
openssl x509 -in tls.crt -noout -checkend 0 >/dev/null || fail 'Replace expired TLS certificate before installing'
cp "$source_dir/secrets.yaml.in" kustomization.yaml
kubectl kustomize . >/dev/null
if [[ $role == 0 ]]; then
  password=$(cat password)
  [[ $password =~ ^[0-9a-f]{64}$ ]] || fail 'Invalid generated password'
  pg <<<"CREATE ROLE mcm_bao LOGIN PASSWORD '$password';"
fi
if [[ $db == 0 ]]; then
  pg <<<"CREATE DATABASE openbao OWNER mcm_bao;"
fi
pg <<<"REVOKE CONNECT ON DATABASE openbao FROM PUBLIC;"
k apply --server-side -k .
k apply -k "$source_dir"
pod=
for attempt in {1..60}; do
  pod=$(k get pods -l app.kubernetes.io/name=mcm-openbao -o name | head -1)
  if [[ -n $pod ]]; then
    status=$(k exec "$pod" -- bao status -format=json 2>/dev/null || true)
    if jq -se 'length == 1 and (.[0] | has("initialized"))' <<<"$status" >/dev/null; then break; fi
  fi
  sleep 2
done
jq -se 'length == 1 and (.[0] | has("initialized"))' <<<"${status:-}" >/dev/null || fail 'OpenBao did not start'
if [[ $(jq -r .initialized <<<"$status") == false ]]; then
  [[ ! -e initialized && ! -e init.json ]] || fail 'Already initialized. Restore storage instead.'
  k exec "$pod" -- bao operator init -format=json -recovery-shares=3 -recovery-threshold=2 >init.json
  jq -se 'length == 1 and (.[0] | .root_token and (.recovery_keys_b64 | length == 3))' init.json >/dev/null || fail 'Check the protected initialization output'
fi
k rollout status deployment/mcm-openbao --timeout=90s
if [[ ! -e initialized ]]; then
  [[ -s init.json ]] || fail 'Initialized server without local bootstrap credentials'
  # Pass bootstrap credentials over stdin, never through exec arguments or logs.
  admin() {
    { jq -er .root_token init.json; cat; } | k exec -i "$pod" -- sh -ec 'read -r BAO_TOKEN; export BAO_TOKEN; exec bao "$@"' sh "$@"
  }
  if ! admin secrets list -format=json </dev/null | jq -e 'has("transit/")' >/dev/null; then
    admin secrets enable transit </dev/null
  fi
  admin write -f transit/keys/mcm </dev/null >/dev/null
  admin policy write mcm - <<'POLICY'
path "transit/encrypt/mcm" { capabilities = ["update"] }
path "transit/decrypt/mcm" { capabilities = ["update"] }
POLICY
  if ! admin auth list -format=json </dev/null | jq -e 'has("jwt/")' >/dev/null; then
    admin auth enable jwt </dev/null
  fi
  issuer=$(k get --raw /.well-known/openid-configuration | jq -er .issuer)
  k get --raw /openid/v1/jwks | python3 "$root/scripts/bao-jwt.py" "$issuer" | admin write auth/jwt/config -
  admin write auth/jwt/role/mcm role_type=jwt user_claim=sub bound_subject=system:serviceaccount:mcm:mcm-api \
    bound_audiences=mcm-openbao token_policies=mcm token_no_default_policy=true token_ttl=5m token_max_ttl=5m </dev/null
  for i in 0 1 2; do jq -er ".recovery_keys_b64[$i]" init.json > "recovery-$i"; done
  admin token revoke -self </dev/null
  touch initialized
  unlink init.json
fi
echo "OpenBao ready. Secure the seal and distribute the recovery shares from $state."
