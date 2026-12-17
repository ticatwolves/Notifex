#!/usr/bin/env bash
# Stores the smoke tenant's API key and runs the smoke test
# (docs/runbooks/phase-8b.md, step 6). Create the tenant, application,
# environment and key in the console first. The key is read without echo
# and goes only to Secrets Manager; nothing writes it to disk.
#   AWS_PROFILE=<profile> deploy/8b/smoke-key.sh staging|prod
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
need aws jq curl
check_account "$(env_vars "$env" | jq -r .account_id)"
[[ -f $OUT/$env-deploy.json ]] || die "$OUT/$env-deploy.json is missing: run first-deploy.sh, or: terraform -chdir=deploy/terraform/envs/$env output -json deploy"

read -r -s -p "Smoke tenant API key (not shown): " key
echo
[[ ${#key} -ge 20 ]] || die "that doesn't look like an API key"
# Through the environment and stdin, never a command line, where ps would show it.
SMOKE_KEY=$key jq -n --arg id "notifex-$env/deploy/smoke-api-key" '{SecretId: $id, SecretString: env.SMOKE_KEY}' |
  aws secretsmanager put-secret-value --cli-input-json file:///dev/stdin --query VersionId --output text >/dev/null
unset key
ok "stored in notifex-$env/deploy/smoke-api-key"

say "Smoke test"
DEPLOY_ENV=$env "$ROOT/deploy/ci/smoke.sh" "$OUT/$env-deploy.json"
