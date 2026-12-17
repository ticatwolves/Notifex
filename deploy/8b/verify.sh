#!/usr/bin/env bash
# Read-only checks of a deployed environment (docs/runbooks/phase-8b.md,
# steps 6 and 11). Changes nothing.
#   AWS_PROFILE=<profile> deploy/8b/verify.sh staging|prod
# shellcheck disable=SC2015 # ok/warn/bad always succeed, so A && ok || bad is safe
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
need aws jq curl
((BASH_VERSINFO[0] >= 4)) || die "needs bash 4+: brew install bash"
check_account "$(env_vars "$env" | jq -r .account_id)"
tfdir=$ROOT/deploy/terraform/envs/$env
"$TF" -chdir="$tfdir" init -input=false -backend-config=backend.hcl >/dev/null
"$TF" -chdir="$tfdir" output -json deploy >"$OUT/$env-deploy.json"
"$TF" -chdir="$tfdir" output -json operator_access >"$OUT/$env-operator-access.json"
deploy=$OUT/$env-deploy.json
cluster=$(jq -re .cluster "$deploy")

say "ECS services"
mapfile -t services < <(jq -r '.services[]' "$deploy")
# Process substitution, not a pipe: bad must count in this shell.
while IFS=$'\t' read -r name running desired deployments; do
  if [[ $running -ge 1 && $running == "$desired" && $deployments == 1 ]]; then ok "$name: $running/$desired running"; else bad "$name: $running/$desired running, $deployments deployments"; fi
done < <(aws ecs describe-services --cluster "$cluster" --services "${services[@]}" --output json |
  jq -r '.services[] | [.serviceName, .runningCount, .desiredCount, (.deployments | length)] | @tsv')

say "Alarms"
firing=$(aws cloudwatch describe-alarms --alarm-name-prefix "notifex-$env" --state-value ALARM --query 'MetricAlarms[].AlarmName' --output text)
[[ -z $firing || $firing == None ]] && ok "no alarm firing" || warn "firing: $firing"
nodata=$(aws cloudwatch describe-alarms --alarm-name-prefix "notifex-$env" --state-value INSUFFICIENT_DATA --query 'length(MetricAlarms)' --output text)
[[ $nodata == 0 ]] && ok "no alarm without data" || warn "$nodata alarms have no data yet (normal for a while after the first deploy)"

say "Alert topics"
topics=$("$TF" -chdir="$tfdir" output -json alert_topics)
for kind in $(jq -r 'keys[]' <<<"$topics"); do
  arn=$(jq -r --arg k "$kind" '.[$k]' <<<"$topics")
# shellcheck disable=SC2016 # JMESPath literals, not shell
  n=$(aws sns list-subscriptions-by-topic --topic-arn "$arn" --query 'length(Subscriptions[?SubscriptionArn!=`PendingConfirmation`])' --output text)
  if [[ $n -ge 1 ]]; then ok "$kind: $n confirmed subscriptions"; elif [[ $kind == page ]]; then bad "$kind: nobody is subscribed, so pages reach no one"; else warn "$kind: nobody is subscribed"; fi
done

say "Email and SMS"
ses=$(aws sesv2 get-account --output json)
[[ $(jq -r .ProductionAccessEnabled <<<"$ses") == true ]] && ok "SES production access" || warn "SES is still in the sandbox"
domain=$(env_vars "$env" | jq -r .email_domain)
st=$(aws sesv2 get-email-identity --email-identity "$domain" --query 'DkimAttributes.Status' --output text 2>/dev/null || echo missing)
[[ $st == SUCCESS ]] && ok "SES DKIM for $domain verified" || bad "SES DKIM for $domain: $st"
[[ $(aws sns get-sms-sandbox-account-status --query IsInSandbox --output text) == False ]] && ok "SNS SMS out of the sandbox" || warn "SNS SMS is still in the sandbox"

say "Edge"
for h in $(jq -r '.hosts | to_entries[] | .value' "$deploy"); do
  code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "https://$h/" || echo 000)
  [[ $code != 000 && $code -lt 500 ]] && ok "https://$h/ answers ($code)" || bad "https://$h/ answers $code"
done

say "Smoke test"
if DEPLOY_ENV=$env "$ROOT/deploy/ci/smoke.sh" "$deploy"; then ok "smoke test"; else bad "smoke test"; fi

say "Summary"
echo "  ${FAILURES:-0} failures, ${WARNINGS:-0} warnings"
[[ ${FAILURES:-0} == 0 ]]
