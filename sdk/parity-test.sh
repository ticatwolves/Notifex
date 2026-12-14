#!/usr/bin/env bash
# Cross-client parity (ADR-018 slice 7), against the local stack (make dev):
# the same trigger through plain REST, the Go, Node and Python SDKs and the
# Terraform action must give equivalent runs: the same notifications (channel,
# recipient, outcome, error code) and each run labelled with its client.
# REST vs gRPC parity is covered by TestParityWithREST (internal/transport/grpc).
# Needs: go, node (sdk/node built), uv, terraform on PATH, curl, python3.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
api="${NOTIFEX_API_URL:-http://localhost:8080}"
db="${LOCAL_DATABASE_URL:-postgres://notifex:notifex@localhost:54320/notifex?sslmode=disable}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
stamp="$(date +%s)"

seed() { (cd "$root" && NOTIFEX_ENV=local LOG_FORMAT=text DATABASE_URL="$db" go run ./cmd/seed -tenant parity -owner parity@example.com -key-only "$@" 2>/dev/null); }
key="$(seed)"
tfkey="$(seed -terraform)"

# One trigger, five clients. Each prints the run id.
payload_for() { printf '{"order_id":"PARITY-%s-%s","tracking_url":"https://example.test/t"}' "$1" "$stamp"; }
recipients='[{"id":"both","email":"parity@example.test","phone":"+919876543210"},{"id":"no-address"}]'

rest() {
  curl -fsS -X POST "$api/v1/trigger" -H "Authorization: Bearer $key" -H "Content-Type: application/json" \
    -H "Idempotency-Key: parity-rest-$stamp" \
    -d "{\"workflow\":\"order_shipped\",\"channels\":[\"email\",\"sms\"],\"recipients\":$recipients,\"payload\":$(payload_for rest)}" |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["run_id"])'
}

go_sdk() {
  mkdir -p "$work/go" && cat > "$work/go/main.go" <<'GO'
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

func main() {
	c, err := notifex.New()
	if err != nil {
		panic(err)
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(os.Args[1]), &payload)
	res, err := c.Trigger(context.Background(), notifex.TriggerInput{Workflow: "order_shipped", Channels: []string{"email", "sms"}, Payload: payload,
		Recipients: []notifex.Recipient{{ID: "both", Email: "parity@example.test", Phone: "+919876543210"}, {ID: "no-address"}}})
	if err != nil {
		panic(err)
	}
	fmt.Println(res.RunID)
}
GO
  printf 'module parity\n\ngo 1.25\n\nrequire github.com/ticatwolves/notifex/sdk/go v0.0.0\n\nreplace github.com/ticatwolves/notifex/sdk/go => %s/sdk/go\n' "$root" > "$work/go/go.mod"
  (cd "$work/go" && NOTIFEX_API_URL="$api" NOTIFEX_API_KEY="$key" go run . "$(payload_for go)")
}

node_sdk() {
  (cd "$root/sdk/node" && NOTIFEX_API_URL="$api" NOTIFEX_API_KEY="$key" node --input-type=module -e "
    import { Notifex } from './dist/esm/index.js';
    const res = await new Notifex().trigger({ workflow: 'order_shipped', channels: ['email', 'sms'], payload: JSON.parse(process.argv[1]),
      recipients: [{ id: 'both', email: 'parity@example.test', phone: '+919876543210' }, { id: 'no-address' }] });
    console.log(res.runId);" "$(payload_for node)")
}

python_sdk() {
  (cd "$root/sdk/python" && NOTIFEX_API_URL="$api" NOTIFEX_API_KEY="$key" uv run --quiet python -c "
import json, sys
from notifex import Notifex, Recipient
with Notifex() as c:
    res = c.trigger('order_shipped', [Recipient(id='both', email='parity@example.test', phone='+919876543210'), Recipient(id='no-address')],
                    payload=json.loads(sys.argv[1]), channels=['email', 'sms'])
    print(res.run_id)" "$(payload_for python)")
}

terraform_action() {
  (cd "$root/terraform-provider-notifex" && go build -o "$work/tf/bin/terraform-provider-notifex" .)
  printf 'provider_installation {\n  dev_overrides { "registry.terraform.io/notifex/notifex" = "%s/tf/bin" }\n  direct {}\n}\n' "$work" > "$work/tf/dev.tfrc"
  cat > "$work/tf/main.tf" <<TF
terraform {
  required_providers {
    notifex = { source = "notifex/notifex" }
  }
}
provider "notifex" {}
action "notifex_trigger_workflow" "parity" {
  config {
    workflow   = "order_shipped"
    channels   = ["email", "sms"]
    recipients = [{ id = "both", email = "parity@example.test", phone = "+919876543210" }, { id = "no-address" }]
    payload    = jsonencode($(payload_for terraform))
  }
}
TF
  (cd "$work/tf" && TF_CLI_CONFIG_FILE="$work/tf/dev.tfrc" NOTIFEX_API_URL="$api" NOTIFEX_API_KEY="$tfkey" TF_IN_AUTOMATION=1 \
    terraform apply -auto-approve -no-color -invoke=action.notifex_trigger_workflow.parity | grep -o 'run run_[A-Za-z0-9]*' | head -1 | cut -d' ' -f2)
}

runs="$work/runs.txt"
for client in rest go_sdk node_sdk python_sdk terraform_action; do
  id="$($client)"
  [ -n "$id" ] || { echo "$client: no run id"; exit 1; }
  echo "$client $id" | tee -a "$runs"
done

# Wait until every notification settled, then compare.
API="$api" KEY="$key" python3 - "$runs" <<'PY'
import json, os, sys, time, urllib.request

PENDING = {"queued", "deferred", "sending", "retrying"}
OK = {"sent", "delivered"}
SOURCES = {"rest": "rest", "go_sdk": "sdk:go", "node_sdk": "sdk:node", "python_sdk": "sdk:python", "terraform_action": "terraform"}

def get(run_id):
    req = urllib.request.Request(f"{os.environ['API']}/v1/runs/{run_id}", headers={"Authorization": f"Bearer {os.environ['KEY']}"})
    with urllib.request.urlopen(req, timeout=10) as r:
        return json.load(r)

runs = dict(line.split() for line in open(sys.argv[1]))
shapes, problems = {}, []
for client, run_id in runs.items():
    for _ in range(150):  # beyond the 60 s SQS visibility timeout (redelivery after a restart)
        run = get(run_id)
        if not any(n["status"] in PENDING for n in run["notifications"]):
            break
        time.sleep(1)
    else:
        problems.append(f"{client}: notifications still pending after 150 s")
    if run["source"] != SOURCES[client]:
        problems.append(f"{client}: source {run['source']!r}, want {SOURCES[client]!r}")
    if run["workflow"] != "order_shipped":
        problems.append(f"{client}: workflow {run['workflow']!r}")
    shapes[client] = sorted(
        (n["channel"], n.get("recipient_ref"), "ok" if n["status"] in OK else n["status"], (n.get("error") or {}).get("code"))
        for n in run["notifications"]
    )

reference = shapes["rest"]
for client, shape in shapes.items():
    if shape != reference:
        problems.append(f"{client}: notifications {shape} differ from REST {reference}")
expected = [("email", "both", "ok", None), ("email", "no-address", "failed", "recipient_missing"),
            ("sms", "both", "ok", None), ("sms", "no-address", "failed", "recipient_missing")]
if reference != expected:
    problems.append(f"REST notifications {reference}, want {expected}")

if problems:
    print("\n".join(problems))
    sys.exit(1)
print(f"parity: {len(runs)} clients, identical notifications {reference}, sources {sorted(SOURCES.values())}")
PY
