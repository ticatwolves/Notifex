#!/usr/bin/env bash
# Creates or disables a platform operator through the database tunnel
# (ADR-011 amendment, 2026-12-17). cmd/operator runs on this machine, so the
# TOTP enrollment URI is shown only in this terminal, never in a log.
# Open the tunnel first (deploy/8b/db-tunnel.sh) in another terminal.
#   AWS_PROFILE=<operator-access profile> deploy/8b/operator.sh staging|prod create -email E [-name N]
#   AWS_PROFILE=<operator-access profile> deploy/8b/operator.sh staging|prod disable -email E
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
shift
case ${1:-} in create | disable) ;; *) die "usage: $(basename "$0") staging|prod create -email E [-name N] | disable -email E" ;; esac
cmd=$1
need aws jq go
a=$(operator_session "$env")
tunnel_up "$TUNNEL_PORT" || die "no tunnel on localhost:$TUNNEL_PORT: run deploy/8b/db-tunnel.sh $env in another terminal first"
ca=$(rds_ca)

say "Building cmd/operator"
(cd "$ROOT" && CGO_ENABLED=0 go build -trimpath -o "$OUT/operator" ./cmd/operator)
ok "$OUT/operator"

# The hostname is localhost, so TLS checks the chain (verify-ca), not the name.
tls="sslmode=verify-ca&sslrootcert=$ca"
app_pw=$(login_password "$(jq -r .app_login <<<"$a")")
system_pw=$(login_password "$(jq -r .system_login <<<"$a")")
run() {
  NOTIFEX_ENV=$env NOTIFEX_KMS_KEY_ID=$(jq -r .kms_key_id <<<"$a") \
    DATABASE_URL="postgres://notifex_app_login@127.0.0.1:$TUNNEL_PORT/notifex?$tls" DATABASE_PASSWORD=$app_pw \
    DATABASE_SYSTEM_URL="postgres://notifex_system_login@127.0.0.1:$TUNNEL_PORT/notifex?$tls" DATABASE_SYSTEM_PASSWORD=$system_pw \
    "$OUT/operator" "$@"
}

if [[ $cmd == create ]]; then
  confirm "Create a platform operator in $env with: ${*:2}?"
  read -r -s -p "New operator's password, 12-128 characters (not shown): " pw
  echo
  read -r -s -p "Again: " pw2
  echo
  [[ $pw == "$pw2" ]] || die "the passwords don't match"
  # Through stdin, never a command line.
  printf '%s\n' "$pw" | run "$@" || die "create failed (see the error above)"
  unset pw pw2
  echo
  echo "Scan the URI above now and clear this terminal's scrollback: it is never shown again."
else
  confirm "Disable the platform operator in $env with: ${*:2}, and revoke their sessions?"
  run "$@"
fi
