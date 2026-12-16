#!/usr/bin/env bash
# Pipeline load runs on the local compose stack (ADR-019 slice 8; docs/07).
#   k6/pipeline.sh steady   a steady trigger rate end to end: accept latency,
#                           outbox publish lag, dispatch lag and throughput
#   k6/pipeline.sh drain    the dispatcher stopped while a backlog builds,
#                           then started: how fast it drains (dispatch
#                           capacity, independent of the accept rate)
# Both finish with k6/verify.sql (nothing lost, nothing billed twice;
# receipts are not replayed, so platform email stays `sent`).
# Env: RATE (triggers/s, default 50), DURATION (default 2m), RUN_OUT.
set -euo pipefail
cd "$(dirname "$0")/.."

mode=${1:?usage: k6/pipeline.sh steady|drain}
rate=${RATE:-50}
duration=${DURATION:-2m}
out=${RUN_OUT:-$(mktemp -d -t "notifex-$mode")}
mkdir -p "$out"
psql=(docker compose exec -T postgres psql -U notifex -d notifex -X -q)
k6_image=$(sed -n 's/^K6_IMAGE := //p' Makefile)
local_env=(NOTIFEX_ENV=local LOG_FORMAT=text "DATABASE_URL=postgres://notifex:notifex@localhost:54320/notifex?sslmode=disable")

since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
key=$(env "${local_env[@]}" go run ./cmd/seed -key-only 2>/dev/null) || { echo "seed failed: is the stack up (make dev)?"; exit 1; }
k6/metrics.sh snapshot "$out/metrics.before"
echo "$mode: $rate triggers/s for $duration at $(git rev-parse --short=12 HEAD) (output in $out)"

if [[ $mode == drain ]]; then
  # The dispatcher restarts, so its counters start from zero: drop its
  # baseline, or the deltas subtract the old process's totals.
  grep -v '^dispatcher ' "$out/metrics.before" >"$out/metrics.tmp" || true
  mv "$out/metrics.tmp" "$out/metrics.before"
  docker compose stop dispatcher >/dev/null 2>&1
  trap 'docker compose start dispatcher >/dev/null 2>&1' EXIT
fi

k6_status=0
docker run --rm --network notifex_default -v "$PWD/k6:/k6:ro" -v "$out:/out" \
  -e BASE_URL=http://api:8080 -e API_KEYS="$key" -e SCENARIO=smoke -e SMOKE_RPS="$rate" -e DURATION="$duration" \
  "$k6_image" run --quiet --summary-export=/out/k6-summary.json /k6/trigger-load.js | tee "$out/k6.txt" || k6_status=$?

if [[ $mode == drain ]]; then
  echo "backlog queued; starting the dispatcher"
  docker compose start dispatcher >/dev/null 2>&1
  trap - EXIT
fi

pending_sql="SELECT count(*) FROM notifications n JOIN tenants t ON t.id = n.tenant_id WHERE t.slug = 'acme-dev' AND n.created_at >= '$since' AND n.status IN ('queued','sending','retrying','deferred')"
start=$SECONDS
for _ in $(seq 1 180); do
  pending=$("${psql[@]}" -tA -c "$pending_sql")
  [[ $pending == 0 ]] && break
  sleep 2
done
echo "drained $((SECONDS - start)) s after the load ended (pending: $pending)"

k6/metrics.sh snapshot "$out/metrics.after"
echo "== counter deltas"
k6/metrics.sh diff "$out/metrics.before" "$out/metrics.after" | tee "$out/metrics.diff"
"${psql[@]}" -v slug=acme-dev -v since="$since" <k6/pipeline.sql | tee "$out/pipeline.txt"
verify_status=0
"${psql[@]}" -v slug=acme-dev -v since="$since" -v require_receipts=false <k6/verify.sql 2>&1 | tee "$out/verify.txt" || verify_status=$?

if [[ $k6_status != 0 || $verify_status != 0 || $pending != 0 ]]; then
  echo "FAIL: k6 exit $k6_status, verify exit $verify_status, pending $pending"
  exit 1
fi
echo PASS
