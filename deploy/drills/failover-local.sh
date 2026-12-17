#!/usr/bin/env bash
# Failover drill on the local compose stack (ADR-019 slice 8; docs/07
# "Failover"). Under a steady trigger load with SDK-style retries
# (k6/failover.js) it:
#   at  60 s  restarts Postgres          (stands in for an RDS Multi-AZ failover)
#   at 120 s  SIGKILLs the dispatcher    (a crashed or Spot-interrupted task)
#   at 180 s  SIGKILLs the api           (a task lost mid-request)
# then checks, once dispatch drains:
#   - every trigger was eventually accepted (k6 threshold);
#   - each accepted trigger made exactly one run (retries reuse the key);
#   - every notification was sent, none billed twice (k6/verify.sql);
#   - how long accepts took to recover after each event (pass: < 120 s).
# The AWS version (forced RDS failover, stopped ECS tasks) is 8b: the
# runbook is docs/runbooks/drills.md.
#
#   deploy/drills/failover-local.sh            (stack up: make dev)
# Env: RATE (triggers/s, default 20), DURATION (default 5m), DRILL_OUT.
set -euo pipefail
cd "$(dirname "$0")/../.."

rate=${RATE:-20}
duration=${DURATION:-5m}
out=${DRILL_OUT:-$(mktemp -d -t notifex-failover)}
mkdir -p "$out"
psql=(docker compose exec -T postgres psql -U notifex -d notifex -X -q)
k6_image=$(sed -n 's/^K6_IMAGE := //p' Makefile)
local_env=(NOTIFEX_ENV=local LOG_FORMAT=text "DATABASE_URL=postgres://notifex:notifex@localhost:54320/notifex?sslmode=disable")

log() { printf '%s %s\n' "$(date -u +%H:%M:%S)" "$*" | tee -a "$out/timeline.txt"; }

# Seconds until the api's /readyz answers 200 again (both pools healthy).
recovery() {
  local start=$SECONDS
  until curl -fsS --max-time 2 -o /dev/null http://localhost:8080/readyz 2>/dev/null; do
    ((SECONDS - start > 300)) && { echo 300; return; }
    sleep 0.5
  done
  echo $((SECONDS - start))
}

since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
key=$(env "${local_env[@]}" go run ./cmd/seed -key-only 2>/dev/null) || { echo "seed failed: is the stack up (make dev)?"; exit 1; }
k6/metrics.sh snapshot "$out/metrics.before"
log "load: $rate triggers/s for $duration (output in $out)"

docker run --rm --network notifex_default -v "$PWD/k6:/k6:ro" -v "$out:/out" \
  -e BASE_URL=http://api:8080 -e API_KEYS="$key" -e RATE="$rate" -e DURATION="$duration" \
  "$k6_image" run --quiet --summary-export=/out/k6-summary.json /k6/failover.js >"$out/k6.txt" 2>&1 &
k6_pid=$!

sleep 60
log "event 1: restart postgres"
docker compose restart postgres >/dev/null 2>&1
log "  accepts recovered after $(recovery) s"

sleep 50
log "event 2: SIGKILL dispatcher, start it again after 5 s"
docker compose kill -s SIGKILL dispatcher >/dev/null 2>&1
sleep 5
docker compose start dispatcher >/dev/null 2>&1
log "  dispatcher started"

sleep 55
log "event 3: SIGKILL api, start it again"
docker compose kill -s SIGKILL api >/dev/null 2>&1
docker compose start api >/dev/null 2>&1
log "  accepts recovered after $(recovery) s"

k6_status=0
wait "$k6_pid" || k6_status=$?
log "load finished (k6 exit $k6_status)"
cat "$out/k6.txt"

log "waiting for dispatch to drain (a killed dispatcher's leased work returns after its lease and the queue's visibility timeout)"
pending_sql="SELECT count(*) FROM notifications n JOIN tenants t ON t.id = n.tenant_id WHERE t.slug = 'acme-dev' AND n.created_at >= '$since' AND n.status IN ('queued','sending','retrying','deferred')"
drained=$SECONDS
for _ in $(seq 1 120); do
  pending=$("${psql[@]}" -tA -c "$pending_sql")
  [[ $pending == 0 ]] && break
  sleep 5
done
log "  drained in $((SECONDS - drained)) s (pending: $pending)"

k6/metrics.sh snapshot "$out/metrics.after"
k6/metrics.sh diff "$out/metrics.before" "$out/metrics.after" | tee "$out/metrics.diff"

"${psql[@]}" -v slug=acme-dev -v since="$since" <k6/pipeline.sql | tee "$out/pipeline.txt"
verify_status=0
"${psql[@]}" -v slug=acme-dev -v since="$since" -v require_receipts=false <k6/verify.sql 2>&1 | tee "$out/verify.txt" || verify_status=$?

accepted=$(jq -r '.metrics.trigger_accepted.count // 0' "$out/k6-summary.json")
runs=$("${psql[@]}" -tA -c "SELECT count(*) FROM runs r JOIN tenants t ON t.id = r.tenant_id WHERE t.slug = 'acme-dev' AND r.created_at >= '$since'")
log "triggers accepted by k6: $accepted, runs in the database: $runs"

fail=0
[[ $k6_status == 0 ]] || { log "FAIL: k6 thresholds (a trigger was given up on, or an unexpected status)"; fail=1; }
[[ $accepted == "$runs" ]] || { log "FAIL: runs != accepted triggers (a retry made a second run, or a run was lost)"; fail=1; }
[[ $verify_status == 0 ]] || { log "FAIL: verify.sql (a notification not sent, or billed twice)"; fail=1; }
[[ $pending == 0 ]] || { log "FAIL: dispatch did not drain"; fail=1; }
while read -r s; do
  ((s < 120)) || { log "FAIL: accepts took ${s} s to recover (gate: < 120 s)"; fail=1; }
done < <(sed -n 's/.*accepts recovered after \([0-9]*\) s/\1/p' "$out/timeline.txt")
if ((fail == 0)); then log "PASS"; else log "drill FAILED"; fi
exit "$fail"
