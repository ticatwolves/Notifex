# shellcheck shell=bash
# Shared helpers for the Phase 8b scripts (docs/runbooks/phase-8b.md).
# Sourced, never run. Every script that changes an account asks first.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
export ROOT
REGION=ap-south-1
export AWS_REGION=$REGION AWS_DEFAULT_REGION=$REGION
OUT=$ROOT/deploy/8b/out # gitignored: plans, deploy.json, timings
mkdir -p "$OUT"

# The repository's pinned Terraform (make bin/terraform-1.17.2/terraform), else PATH.
if [[ -z ${TF:-} ]]; then
  if [[ -x $ROOT/bin/terraform-1.17.2/terraform ]]; then TF=$ROOT/bin/terraform-1.17.2/terraform; else TF=terraform; fi
fi
# shellcheck disable=SC2034 # used by the scripts that source this file
TRIVY_IMAGE=aquasec/trivy:0.70.0@sha256:be1190afcb28352bfddc4ddeb71470835d16462af68d310f9f4bca710961a41e
# shellcheck disable=SC2034
K6_IMAGE=grafana/k6:1.4.2@sha256:3656673de3f30424e8ebcfa46acd9558d83b6a43612d0f668ffeac953950c6c7

die() { echo "error: $*" >&2; exit 1; }
say() { printf '\n== %s\n' "$*"; }
ok() { printf '  ok    %s\n' "$*"; }
warn() { printf '  WARN  %s\n' "$*"; WARNINGS=$((${WARNINGS:-0} + 1)); }
bad() { printf '  FAIL  %s\n' "$*"; FAILURES=$((${FAILURES:-0} + 1)); }

need() { local c; for c in "$@"; do command -v "$c" >/dev/null || die "$c is not installed"; done; }

# env_arg checks the first argument is staging or prod and prints it.
env_arg() {
  case ${1:-} in
    staging | prod) echo "$1" ;;
    *) die "usage: $(basename "$0") staging|prod" ;;
  esac
}

# confirm asks before anything that changes an account or costs money.
confirm() {
  local a
  read -r -p "$* Type yes to continue: " a
  [[ $a == yes ]] || die "stopped; nothing more was changed"
}

# tfvars_json prints a tfvars file as JSON. It reads terraform.tfvars.json
# as is, or the simple `name = "string" | number | true | false` lines of a
# terraform.tfvars; anything else (maps, lists, heredocs) is refused, so
# write those files as .tfvars.json.
tfvars_json() {
  local dir=$1
  if [[ -f $dir/terraform.tfvars.json ]]; then
    jq -e . "$dir/terraform.tfvars.json"
    return
  fi
  [[ -f $dir/terraform.tfvars ]] || die "$dir has no terraform.tfvars (copy terraform.tfvars.example)"
  python3 -I - "$dir/terraform.tfvars" <<'PY'
import json, re, sys
path = sys.argv[1]
out = {}
assign = re.compile(r'([A-Za-z_][A-Za-z0-9_]*)\s*=\s*("[^"\\]*"|[^\s#"]+)\s*(?:(?:#|//).*)?')
for n, line in enumerate(open(path), 1):
    s = line.strip()
    if not s or s.startswith('#') or s.startswith('//'):
        continue
    m = assign.fullmatch(s)
    if not m:
        sys.exit(f"{path}:{n}: not a simple assignment; use terraform.tfvars.json for maps and lists")
    k, v = m.group(1), m.group(2)
    if v.startswith('"'):
        out[k] = v[1:-1]
    elif re.fullmatch(r'-?\d+(\.\d+)?', v):
        out[k] = float(v) if '.' in v else int(v)
    elif v in ('true', 'false'):
        out[k] = v == 'true'
    else:
        sys.exit(f"{path}:{n}: {k}: only strings, numbers and booleans here; use terraform.tfvars.json")
print(json.dumps(out))
PY
}

# no_placeholders refuses a tfvars JSON that still holds <...> from the example.
no_placeholders() {
  local bad_keys
  bad_keys=$(jq -r '[to_entries[] | select((.value | type) == "string" and (.value | test("<[^>]*>"))) | .key] | join(", ")' <<<"$1")
  [[ -z $bad_keys ]] || die "replace the example placeholders first: $bad_keys"
}

# check_account refuses to run against the wrong account.
check_account() {
  local want=$1 got
  got=$(aws sts get-caller-identity --query Account --output text 2>/dev/null) || die "no AWS credentials: set AWS_PROFILE for the account"
  [[ $got == "$want" ]] || die "AWS credentials are for account $got, expected $want (AWS_PROFILE=${AWS_PROFILE:-unset})"
}

# env_vars prints envs/<env>'s tfvars as JSON after the usual checks.
env_vars() {
  local env=$1 json
  json=$(tfvars_json "$ROOT/deploy/terraform/envs/$env")
  no_placeholders "$json"
  jq -e '.account_id and .domain and .domain_zone_id and .email_domain' <<<"$json" >/dev/null ||
    die "envs/$env tfvars must set account_id, domain, domain_zone_id and email_domain"
  echo "$json"
}
