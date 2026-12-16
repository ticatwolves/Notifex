#!/usr/bin/env bash
# Counter deltas across a local load run (make load-pipeline and friends).
#   metrics.sh snapshot <file>      scrape the api, dispatcher and scheduler
#   metrics.sh diff <before> <after>
# Ops ports from docker-compose.yml: api 9100, dispatcher 9101, scheduler 9102.
set -euo pipefail

pattern='^notifex_(trigger_fast_publish_total|outbox_relayed_total|queue_(published|received|acked|retried|deferred|released|poison)_total|dispatch_outcomes_total)'

case ${1:-} in
snapshot)
  : >"$2"
  for p in api:9100 dispatcher:9101 scheduler:9102; do
    curl -fsS --max-time 5 "http://localhost:${p#*:}/metrics" 2>/dev/null |
      grep -E "$pattern" | sed "s/^/${p%%:*} /" >>"$2" || true
  done
  ;;
diff)
  # A counter lower than before means its process restarted during the run:
  # print the count since the restart, marked "(since restart)".
  awk 'NR == FNR { before[$1 " " $2] = $3; next }
       { k = $1 " " $2; b = (k in before ? before[k] : 0)
         if ($3 < b) printf "%-10s %-90s %d (since restart)\n", $1, $2, $3
         else if ($3 != b) printf "%-10s %-90s %d\n", $1, $2, $3 - b }' "$2" "$3"
  ;;
*)
  echo "usage: metrics.sh snapshot <file> | diff <before> <after>" >&2
  exit 2
  ;;
esac
