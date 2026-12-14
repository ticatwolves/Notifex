# Notify the team when a release is created. The workflow, its templates and
# channels live in the Notifex console; the workflow must be exposed to
# Terraform there, and the API key must be of kind "terraform".
#
#   export NOTIFEX_API_URL=https://api.example.com NOTIFEX_API_KEY=...   # never commit the key
#   terraform apply -var 'release=v1.2.3'
#   terraform apply -invoke=action.notifex_trigger_workflow.released    # send again by hand

terraform {
  required_version = ">= 1.14" # actions
  required_providers {
    notifex = { source = "notifex/notifex" }
  }
}

variable "workflow" {
  type    = string
  default = "deployment_finished"
}

variable "release" {
  type    = string
  default = "v1.0.0"
}

variable "notify_email" {
  type    = string
  default = "oncall@example.com"
}

provider "notifex" {} # base_url and api_key from NOTIFEX_API_URL and NOTIFEX_API_KEY

# Fails the plan early if the workflow is missing or not exposed to Terraform.
data "notifex_workflow" "release" {
  key = var.workflow
}

action "notifex_trigger_workflow" "released" {
  config {
    workflow   = data.notifex_workflow.release.key
    recipients = [{ id = "oncall", email = var.notify_email }]
    payload    = jsonencode({ service = "api", version = var.release })
    channels   = ["email"]
    wait_for   = "sent" # or "accepted" (default) or "delivered"
    # fail_on_error = true  # for critical alerts; by default problems are warnings
  }
}

# Any resource can trigger the action; terraform_data stands in for a release.
resource "terraform_data" "release" {
  input = var.release
  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.notifex_trigger_workflow.released]
    }
  }
}

output "workflow_status" {
  value = data.notifex_workflow.release.status
}
