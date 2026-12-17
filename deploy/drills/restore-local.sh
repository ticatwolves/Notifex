#!/usr/bin/env bash
# Backup and restore drill on the local compose stack (ADR-019 slice 8).
# Dumps the database, restores it into a scratch database on the same
# server, and checks the copy (deploy/drills/restore-check.sql: same rows
# per table, same schema version, not dirty, row-level security intact),
# then that cmd/migrate accepts it as current. Prints the timings, as a
# floor for the RTO. The RDS version (point-in-time restore to a new
# instance) is 8b: docs/runbooks/drills.md.
#
#   deploy/drills/restore-local.sh       (stack up: make dev)
# Env: KEEP_RESTORE=1 keeps the scratch database; DRILL_OUT.
set -euo pipefail
cd "$(dirname "$0")/../.."

out=${DRILL_OUT:-$(mktemp -d -t notifex-restore)}
mkdir -p "$out"
scratch="notifex_restore_$(date -u +%Y%m%d%H%M%S)"
pg=(docker compose exec -T postgres)
psql_src=("${pg[@]}" psql -U notifex -d notifex -X -q)
psql_dst=("${pg[@]}" psql -U notifex -d "$scratch" -X -q)

echo "manifest of the source"
"${psql_src[@]}" <deploy/drills/restore-check.sql >"$out/source.txt"

start=$SECONDS
"${pg[@]}" pg_dump -U notifex -d notifex -Fc >"$out/notifex.dump"
dump_s=$((SECONDS - start))
echo "dump: $(du -h "$out/notifex.dump" | cut -f1) in ${dump_s} s"

"${pg[@]}" psql -U notifex -d postgres -X -q -c "CREATE DATABASE $scratch"
if [[ -z ${KEEP_RESTORE:-} ]]; then
  trap '"${pg[@]}" psql -U notifex -d postgres -X -q -c "DROP DATABASE IF EXISTS $scratch" >/dev/null' EXIT
fi
start=$SECONDS
"${pg[@]}" pg_restore -U notifex -d "$scratch" --exit-on-error <"$out/notifex.dump"
restore_s=$((SECONDS - start))
echo "restore into $scratch: ${restore_s} s"

"${psql_dst[@]}" <deploy/drills/restore-check.sql >"$out/restored.txt"
if ! diff -u "$out/source.txt" "$out/restored.txt" >"$out/manifest.diff"; then
  echo "FAIL: the restored copy differs from the source (writes during the dump show here too):"
  cat "$out/manifest.diff"
  exit 1
fi
echo "ok: $(grep -c '^rows ' "$out/restored.txt") tables, same rows, schema version and row-level security as the source"

url="postgres://notifex:notifex@localhost:${POSTGRES_HOST_PORT:-54320}/$scratch?sslmode=disable"
NOTIFEX_ENV=local LOG_FORMAT=text DATABASE_URL="$url" go run ./cmd/migrate version | tee "$out/migrate-version.txt"
NOTIFEX_ENV=local LOG_FORMAT=text DATABASE_URL="$url" go run ./cmd/migrate up >"$out/migrate-up.txt" 2>&1
grep -q '"schema is current"\|schema is current' "$out/migrate-up.txt" && echo "ok: migrate up is a no-op on the copy"
echo "PASS (dump ${dump_s} s, restore ${restore_s} s; output in $out)"
