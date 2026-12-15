#!/usr/bin/env bash
# Runs examples/deploy with real Terraform against the local stack (make dev):
# seeds a terraform key with the workflow exposed, builds the provider, and
# uses dev_overrides so no registry is involved. Checks the plan, an apply that
# triggers and waits until sent, and that re-invoking an identical trigger
# returns the same run (the derived idempotency key).
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

key="$(cd "$root" && NOTIFEX_ENV=local LOG_FORMAT=text DATABASE_URL="${LOCAL_DATABASE_URL:-postgres://notifex:notifex@localhost:54320/notifex?sslmode=disable}" \
  go run ./cmd/seed -tenant tf-stack-test -owner tf-stack-test@example.com -terraform -key-only 2>/dev/null)"
(cd "$root/terraform-provider-notifex" && go build -o "$work/bin/terraform-provider-notifex" .)
cat > "$work/dev.tfrc" <<TFRC
provider_installation {
  dev_overrides { "registry.terraform.io/notifex/notifex" = "$work/bin" }
  direct {}
}
TFRC
cp "$root/terraform-provider-notifex/examples/deploy/main.tf" "$work/"
cd "$work"
export TF_CLI_CONFIG_FILE="$work/dev.tfrc" NOTIFEX_API_URL=http://localhost:8080 NOTIFEX_API_KEY="$key" TF_IN_AUTOMATION=1
vars=(-var workflow=order_shipped -var release=stack-test -var notify_email=tf-stack@example.test)

terraform plan -no-color "${vars[@]}" | tee plan.txt >/dev/null
grep -q "Actions: 1 to invoke" plan.txt
terraform apply -auto-approve -no-color "${vars[@]}" | tee apply.txt
run="$(grep -o 'run run_[A-Za-z0-9]*' apply.txt | head -1 | cut -d' ' -f2)"
grep -q "notifications sent" apply.txt
again="$(terraform apply -auto-approve -no-color "${vars[@]}" -invoke=action.notifex_trigger_workflow.released | grep -o 'run run_[A-Za-z0-9]*' | head -1 | cut -d' ' -f2)"
[ "$run" = "$again" ] || { echo "re-invoking an identical trigger made a new run: $run vs $again"; exit 1; }
curl -fsS -H "Authorization: Bearer $key" "http://localhost:8080/v1/runs/$run" | grep -q '"source":"terraform"'
echo "stack test passed: run $run, labelled terraform, deduplicated on re-invoke"
