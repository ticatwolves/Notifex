#!/usr/bin/env bash
# Load tests against staging (docs/runbooks/phase-8b.md, step 9), with the
# pinned k6 image and the smoke tenant's key from Secrets Manager.
#   AWS_PROFILE=<staging profile> EMAIL_TO=success@simulator.amazonses.com \
#     PEAK_RPS=<n> deploy/8b/load.sh smoke|load|stress|spike|soak
# Vendors are live in staging: every trigger sends real email. EMAIL_TO must
# be an SES mailbox simulator address, the workflow (WORKFLOW, default
# load_email) must have only an email action, and PHONE_TO is refused here.
# Staging only. The k6 summary goes to deploy/8b/out.
source "$(dirname "$0")/lib.sh"
scenario=${1:-}
case $scenario in smoke | load | stress | spike | soak) ;; *) die "usage: $(basename "$0") smoke|load|stress|spike|soak" ;; esac
need aws jq docker
[[ ${EMAIL_TO:-} == *@simulator.amazonses.com ]] || die "set EMAIL_TO to an SES mailbox simulator address (success@simulator.amazonses.com)"
[[ -z ${PHONE_TO:-} ]] || die "PHONE_TO is refused for load tests: SMS has no simulator and every message is billed"
workflow=${WORKFLOW:-load_email}
peak=${PEAK_RPS:-}
[[ $scenario == smoke || $peak =~ ^[0-9]+$ ]] || die "set PEAK_RPS (expected peak triggers per second)"
check_account "$(env_vars staging | jq -r .account_id)"
deploy=$OUT/staging-deploy.json
[[ -f $deploy ]] || "$TF" -chdir="$ROOT/deploy/terraform/envs/staging" output -json deploy >"$deploy"
api=https://$(jq -re .hosts.api "$deploy")

# Rough trigger counts per scenario (k6/trigger-load.js stages).
case $scenario in
  smoke) n=$((${SMOKE_RPS:-50} * 60)) ;;
  load) n=$((peak * 2010)) ;;
  stress) n=$((peak * 7800)) ;;
  spike) n=$((peak * 3450)) ;;
  soak) n=$((peak * 10080)) ;;
esac
echo "Scenario $scenario against $api, workflow $workflow, to $EMAIL_TO: about $n triggers, each an SES send (about \$$((n / 10000)) at \$0.10 per 1,000)."
confirm "Start it?"

key=$(aws secretsmanager get-secret-value --secret-id notifex-staging/deploy/smoke-api-key --query SecretString --output text)
summary=staging-$scenario-$(date -u +%Y%m%dT%H%M%SZ).json
# The key goes to k6 through the environment, never on the command line.
API_KEYS=$key docker run --rm -e API_KEYS -v "$ROOT/k6:/k6:ro" -v "$OUT:/out" \
  -e BASE_URL="$api" -e EMAIL_TO -e WORKFLOW="$workflow" -e SCENARIO="$scenario" \
  -e PEAK_RPS="${peak:-0}" -e SMOKE_RPS="${SMOKE_RPS:-50}" -e SUMMARY_JSON="/out/$summary" \
  "$K6_IMAGE" run /k6/trigger-load.js
ok "summary: $OUT/$summary"
