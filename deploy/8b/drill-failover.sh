#!/usr/bin/env bash
# Failover drill under load (docs/runbooks/drills.md; phase-8b.md step 10):
# steady triggers with retries, then a database reboot (a forced Multi-AZ
# failover when the instance is Multi-AZ), then one dispatcher and one api
# task stopped. Records the timings in deploy/8b/out.
#   AWS_PROFILE=<staging profile> EMAIL_TO=success@simulator.amazonses.com \
#     deploy/8b/drill-failover.sh staging
# Afterwards run the checks in drills.md (verify.sql, pipeline.sql) for the
# smoke tenant and the start time printed here. Prod needs ALLOW_PROD=1.
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
[[ $env == staging || ${ALLOW_PROD:-} == 1 ]] || die "this drill disrupts the environment: prod needs ALLOW_PROD=1"
need aws jq docker
[[ ${EMAIL_TO:-} == *@simulator.amazonses.com ]] || die "set EMAIL_TO to an SES mailbox simulator address"
check_account "$(env_vars "$env" | jq -r .account_id)"
"$TF" -chdir="$ROOT/deploy/terraform/envs/$env" output -json deploy >"$OUT/$env-deploy.json"
deploy=$OUT/$env-deploy.json
cluster=$(jq -re .cluster "$deploy")
api=https://$(jq -re .hosts.api "$deploy")
db=notifex-$env
multi=$(aws rds describe-db-instances --db-instance-identifier "$db" --query 'DBInstances[0].MultiAZ' --output text)
rate=${RATE:-20} duration=${DURATION:-15m}
echo "Drill on $env: $rate triggers/s for $duration to $EMAIL_TO; database $db (Multi-AZ: $multi) is rebooted after 2 minutes."
[[ $multi == True ]] || echo "Single-AZ: this is a plain reboot, not a failover (expected until stage beta)."
confirm "Start the drill?"

log=$OUT/$env-drill-$(date -u +%Y%m%dT%H%M%SZ).txt
stamp() { echo "$(date -u +%FT%TZ) $*" | tee -a "$log"; }
stamp "start (use this time for verify.sql / pipeline.sql)"
key=$(aws secretsmanager get-secret-value --secret-id "notifex-$env/deploy/smoke-api-key" --query SecretString --output text)
API_KEYS=$key docker run --rm -e API_KEYS -v "$ROOT/k6:/k6:ro" -e BASE_URL="$api" -e EMAIL_TO \
  -e WORKFLOW="${WORKFLOW:-load_email}" -e RATE="$rate" -e DURATION="$duration" \
  "$K6_IMAGE" run /k6/failover.js >"$log.k6" 2>&1 &
k6pid=$!
unset key
sleep 120

stamp "database reboot requested"
t0=$(date +%s)
if [[ $multi == True ]]; then
  aws rds reboot-db-instance --db-instance-identifier "$db" --force-failover --query DBInstance.DBInstanceStatus --output text >/dev/null
else
  aws rds reboot-db-instance --db-instance-identifier "$db" --query DBInstance.DBInstanceStatus --output text >/dev/null
fi
sleep 20
aws rds wait db-instance-available --db-instance-identifier "$db"
stamp "database available again after $(($(date +%s) - t0)) s"
sleep 60

for svc in dispatcher api; do
  task=$(aws ecs list-tasks --cluster "$cluster" --service-name "$svc" --query 'taskArns[0]' --output text)
  aws ecs stop-task --cluster "$cluster" --task "$task" --reason "failover drill" --query task.lastStatus --output text >/dev/null
  stamp "stopped one $svc task ($task)"
done

stamp "waiting for k6 to finish"
if wait "$k6pid"; then stamp "k6 passed (every trigger eventually accepted)"; else stamp "k6 FAILED: see $log.k6"; fi
echo "Timings: $log; k6 output: $log.k6"
