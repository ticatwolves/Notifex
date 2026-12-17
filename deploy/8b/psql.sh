#!/usr/bin/env bash
# Read-only psql through the database tunnel, for the drill checks
# (docs/runbooks/drills.md) and incident queries. Open the tunnel first
# (deploy/8b/db-tunnel.sh) in another terminal. Sessions start read-only
# (default_transaction_read_only); don't override it to write.
#   AWS_PROFILE=<operator-access profile> deploy/8b/psql.sh staging|prod [app|system] [psql args...]
# app (the default) sees nothing until you scope a tenant:
#   SELECT set_config('app.tenant_id', '<tenant uuid>', false);
# system sees every tenant (the scheduler's and platform jobs' paths).
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
shift
login=app
if [[ ${1:-} == app || ${1:-} == system ]]; then login=$1; shift; fi
need aws jq psql
a=$(operator_session "$env")
tunnel_up "$TUNNEL_PORT" || die "no tunnel on localhost:$TUNNEL_PORT: run deploy/8b/db-tunnel.sh $env in another terminal first"
ca=$(rds_ca)
pw=$(login_password "$(jq -r ".${login}_login" <<<"$a")")

# The password goes through the environment only. The hostname is
# localhost, so TLS checks the chain (verify-ca), not the name.
PGPASSWORD=$pw PGSSLMODE=verify-ca PGSSLROOTCERT=$ca PGAPPNAME="psql-8b-$login" \
  PGOPTIONS="-c default_transaction_read_only=on -c statement_timeout=60s" \
  psql -h 127.0.0.1 -p "$TUNNEL_PORT" -U "notifex_${login}_login" -d notifex "$@"
