# Notifex Terraform provider

Send Notifex notifications from Terraform, for example when a release is created. Terraform 1.14 or later (it uses provider-defined actions).

The provider **triggers and reads; it never configures Notifex.** Workflows, templates, channels, credentials and policy live in the Notifex console (ADR-018).

> Not published yet; the address `notifex/notifex` is a placeholder. To use it from this repository, build it and point Terraform at it with `dev_overrides` (see `scripts/stack-test.sh`).

## Before you start

1. In the console, open the workflow and choose **Expose to Terraform** (Terraform access). Workflows are not reachable from Terraform until you do.
2. Create an API key with **Used by: Terraform**. A Terraform key reaches only exposed workflows and can't cancel or replay.
3. Give Terraform the key through `NOTIFEX_API_KEY` (a CI secret), and the API URL through `NOTIFEX_API_URL`. Avoid writing the key in configuration.

## Example

```hcl
terraform {
  required_version = ">= 1.14"
  required_providers {
    notifex = { source = "notifex/notifex" }
  }
}

provider "notifex" {} # NOTIFEX_API_URL, NOTIFEX_API_KEY

data "notifex_workflow" "release" {
  key = "deployment_finished" # the plan fails here if it's missing or not exposed
}

action "notifex_trigger_workflow" "released" {
  config {
    workflow   = data.notifex_workflow.release.key
    recipients = [{ id = "oncall", email = "oncall@example.com" }]
    payload    = jsonencode({ service = "api", version = var.release })
    channels   = ["email"]
    wait_for   = "sent"
  }
}

resource "terraform_data" "release" {
  input = var.release
  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.notifex_trigger_workflow.released]
    }
  }
}
```

Send it again by hand: `terraform apply -invoke=action.notifex_trigger_workflow.released`. A complete example is in `examples/deploy`.

## `notifex_workflow` (data source)

Reads a workflow of the key's application: `name`, `description`, `status`, `channels` (of enabled actions), `payload_schema` (JSON, or empty) and `exposed_to_terraform`. Missing or not-exposed workflows fail the plan with a message that says what to do.

## `notifex_trigger_workflow` (action)

| Attribute | |
|---|---|
| `workflow` | Required. The workflow's key. |
| `recipients` | Required. Objects with `id`, `email`, `phone`, `whatsapp`, `push_tokens`, `slack_user`, `locale`, `timezone`; give the fields the workflow's channels need. |
| `payload` | The payload as JSON, usually `jsonencode({...})`. |
| `channels` | Narrows the workflow's channels. |
| `wait_for` | `accepted` (default), `sent` or `delivered`. |
| `wait_timeout` | How long to wait for `wait_for` (default `5m`). |
| `fail_on_error` | Default `false`: a failed trigger, a rejected notification or a failed wait is a **warning**, so a notification never fails an infrastructure change. Set `true` for critical alerts. |
| `idempotency_key` | Overrides the derived key (below). |

**At plan time** nothing is sent. The plan checks that the workflow exists, is exposed to Terraform and is active, that `channels` are among the workflow's, and that the payload matches the workflow's payload schema, with the exact location of any mismatch.

**At apply** the action triggers the workflow and reports the run id and any rejected notifications as progress messages.

**Idempotency.** The key is derived from the workflow, recipients, payload and channels, so applying an identical trigger again within 24 hours (a retried pipeline, an accidental re-run, `-invoke`) returns the original run instead of sending twice. A different payload, such as a new version, is a new notification. Set `idempotency_key` to control it yourself.

## Development

- `make tf-provider-check`: vet, lint, unit tests, and acceptance tests that drive real Terraform against a mock API (on Terraform 1.17.2 and on the 1.14.0 minimum, both installed with signature checks by `hc-install`).
- `make tf-provider-integration`: `examples/deploy` with real Terraform against the local stack (`make dev`).
