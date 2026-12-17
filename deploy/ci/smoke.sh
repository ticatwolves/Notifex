#!/usr/bin/env bash
# Post-deploy smoke test through the public edge (deploy-env.yml; ADR-019
# slice 7): the api is ready, an API key authenticates, the console serves.
# Read-only: it triggers nothing (a smoke trigger with real sends is 8b).
#   smoke.sh <deploy.json>
# Overrides (to run it against the compose stack): SMOKE_API_URL,
# SMOKE_APP_URL, SMOKE_API_KEY. In CI the key is read from Secrets Manager
# (notifex-<env>/deploy/smoke-api-key) and masked in the log.
set -euo pipefail

deploy_json=${1:-}
host() { jq -re ".hosts.$1" "$deploy_json"; }
api=${SMOKE_API_URL:-https://$(host api)}
app=${SMOKE_APP_URL:-https://$(host app)}

key=${SMOKE_API_KEY:-}
if [[ -z $key ]]; then
  key=$(aws secretsmanager get-secret-value --secret-id "notifex-${DEPLOY_ENV:?}/deploy/smoke-api-key" --query SecretString --output text)
fi
[[ -n ${GITHUB_ACTIONS:-} ]] && echo "::add-mask::$key"
if [[ -z $key ]]; then
  echo "::error::no smoke API key (set the deploy/smoke-api-key secret; docs/runbooks/deploy.md)" >&2
  exit 1
fi

fetch() { curl -sS --max-time 10 --retry 6 --retry-delay 5 --retry-all-errors "$@"; }

ready=$(fetch -o /dev/null -w '%{http_code}' "$api/readyz")
[[ $ready == 200 ]] || { echo "::error::$api/readyz returned $ready" >&2; exit 1; }
echo "ok: api ready"

# Not retried: the api is ready, so a 401 is a wrong key, not a slow start.
who=$(curl -sS --max-time 10 --fail -H @<(printf 'Authorization: Bearer %s\n' "$key") "$api/v1/whoami")
tenant=$(jq -re .tenant_id <<<"$who") || { echo "::error::whoami returned no tenant" >&2; exit 1; }
echo "ok: API key authenticates (tenant $tenant)"

page=$(fetch -o /dev/null -w '%{http_code}' "$app/login")
[[ $page == 200 ]] || { echo "::error::$app/login returned $page" >&2; exit 1; }
echo "ok: console serves"
