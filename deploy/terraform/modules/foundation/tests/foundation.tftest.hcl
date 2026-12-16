# The stage switch and what slice 6 receives, end to end through every
# module, on mocked providers.
mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-south-1" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_data "aws_availability_zones" {
    defaults = { names = ["ap-south-1a", "ap-south-1b", "ap-south-1c"] }
  }
  mock_data "aws_ami" {
    defaults = { id = "ami-0123456789abcdef0" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:ap-south-1:123456789012:log-group:mock" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/mock" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:ap-south-1:123456789012:key/mock" }
  }
  mock_resource "aws_sns_topic" {
    defaults = { arn = "arn:aws:sns:ap-south-1:123456789012:mock" }
  }
  mock_resource "aws_sqs_queue" {
    defaults = { arn = "arn:aws:sqs:ap-south-1:123456789012:mock", url = "https://sqs.ap-south-1.amazonaws.com/123456789012/mock" }
  }
  mock_resource "aws_db_instance" {
    defaults = {
      address            = "db.internal"
      port               = 5432
      master_user_secret = [{ secret_arn = "arn:aws:secretsmanager:ap-south-1:123456789012:secret:rds-master", kms_key_id = "k", secret_status = "active" }]
    }
  }
}
mock_provider "random" {}

variables {
  env          = "staging"
  email_domain = "mail.example.test"
}

run "alpha" {
  command = apply
  variables { stage = "alpha" }
  assert {
    condition     = !output.stage.multi_az && output.stage.nat_mode == "fck-nat" && output.stage.min_tasks == 1
    error_message = "alpha: single-AZ RDS, fck-nat, one task."
  }
  assert {
    condition     = length(output.network.egress_ips) == 1
    error_message = "alpha: one fixed egress IP (fck-nat)."
  }
}

run "beta" {
  command = apply
  variables { stage = "beta" }
  assert {
    condition     = !output.stage.multi_az && output.stage.nat_mode == "gateway-single" && length(output.network.egress_ips) == 1
    error_message = "beta: one NAT gateway, still single-AZ RDS."
  }
}

run "prod" {
  command = apply
  variables { stage = "prod" }
  assert {
    condition     = output.stage.multi_az && output.stage.min_tasks >= 2 && length(output.network.egress_ips) == 2
    error_message = "prod (ADR-008): Multi-AZ RDS, NAT per AZ, at least two tasks per service."
  }
  assert {
    condition     = contains(output.stage.endpoints, "sqs") && contains(output.stage.endpoints, "kms")
    error_message = "prod: interface endpoints for the hot AWS APIs."
  }
}

run "service_config" {
  command = apply
  variables { stage = "alpha" }
  assert {
    condition = alltrue([for s, e in output.service_env : alltrue([
      for k, v in e : !can(regex("postgres://[^@/]*:[^@/]*@", v)) if startswith(k, "DATABASE")
    ])])
    error_message = "No database URL carries a password; passwords come from secrets."
  }
  assert {
    condition     = strcontains(output.service_env.api.DATABASE_URL, "notifex_app_login@") && strcontains(output.service_env.api.DATABASE_SYSTEM_URL, "notifex_system_login@")
    error_message = "The API runs with row-level security (ADR-019 slice 4)."
  }
  assert {
    condition     = strcontains(output.service_env.dispatcher.DATABASE_URL, "notifex_app_login@") && can(output.service_env.dispatcher.DATABASE_SYSTEM_URL)
    error_message = "The dispatcher runs with row-level security."
  }
  assert {
    condition     = strcontains(output.service_env.scheduler.DATABASE_URL, "notifex_scheduler_login@") && !can(output.service_env.scheduler.DATABASE_SYSTEM_URL)
    error_message = "The scheduler uses its owner login only."
  }
  assert {
    condition     = output.service_env.migrate.MIGRATE_MANAGE_ROLES == "true" && strcontains(output.service_env.migrate.DATABASE_URL, "notifex_admin@")
    error_message = "Migrate connects as the master and manages roles."
  }
  assert {
    condition     = alltrue([for s, e in output.service_env : alltrue([for k, v in e : strcontains(v, "sslmode=verify-full") if startswith(k, "DATABASE")])])
    error_message = "Every database connection verifies TLS."
  }
  assert {
    condition     = endswith(output.service_secrets.migrate.DATABASE_PASSWORD, ":password::")
    error_message = "Migrate takes the password key of the RDS-managed master secret."
  }
  assert {
    condition     = alltrue([for s, m in output.service_secrets : !contains(keys(m), "DATABASE_PASSWORD") || s == "migrate" || !strcontains(m.DATABASE_PASSWORD, "rds-master")])
    error_message = "No service but migrate gets the master password."
  }
}

run "unknown_stage_is_refused" {
  command = plan
  variables { stage = "staging" }
  expect_failures = [var.stage]
}
