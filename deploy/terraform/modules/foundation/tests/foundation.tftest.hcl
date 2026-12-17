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
  mock_resource "aws_acm_certificate" {
    defaults = {
      arn = "arn:aws:acm:ap-south-1:123456789012:certificate/mock"
      domain_validation_options = [
        { domain_name = "app.staging.example.test", resource_record_name = "_a.app.", resource_record_type = "CNAME", resource_record_value = "_x.acm-validations.aws." },
        { domain_name = "api.staging.example.test", resource_record_name = "_a.api.", resource_record_type = "CNAME", resource_record_value = "_y.acm-validations.aws." },
        { domain_name = "grpc.staging.example.test", resource_record_name = "_a.grpc.", resource_record_type = "CNAME", resource_record_value = "_z.acm-validations.aws." },
      ]
    }
  }
  mock_resource "aws_acm_certificate_validation" {
    defaults = { certificate_arn = "arn:aws:acm:ap-south-1:123456789012:certificate/mock" }
  }
  mock_data "aws_elb_service_account" {
    defaults = { arn = "arn:aws:iam::718504428378:root" }
  }
  mock_data "aws_security_group" {
    defaults = { id = "sg-cloudfront-vpc-origin" }
  }
  mock_resource "aws_lb" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:loadbalancer/app/notifex-staging/abc", arn_suffix = "app/notifex-staging/abc", dns_name = "internal-notifex.elb.amazonaws.com" }
  }
  mock_resource "aws_lb_listener" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:listener/app/notifex-staging/abc/def" }
  }
  mock_resource "aws_lb_target_group" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:targetgroup/mock/1", arn_suffix = "targetgroup/mock/1" }
  }
  mock_resource "aws_cloudfront_function" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:function/mock" }
  }
  mock_resource "aws_s3_bucket" {
    defaults = { arn = "arn:aws:s3:::mock" }
  }
  mock_resource "aws_ecs_task_definition" {
    defaults = { arn = "arn:aws:ecs:ap-south-1:123456789012:task-definition/mock:1" }
  }
  mock_resource "aws_service_discovery_service" {
    defaults = { arn = "arn:aws:servicediscovery:ap-south-1:123456789012:service/srv-mock" }
  }
}

mock_provider "aws" {
  alias = "us_east_1"
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_resource "aws_acm_certificate" {
    defaults = { arn = "arn:aws:acm:us-east-1:123456789012:certificate/mock" }
  }
  mock_resource "aws_acm_certificate_validation" {
    defaults = { certificate_arn = "arn:aws:acm:us-east-1:123456789012:certificate/mock" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/mock/1" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:us-east-1:123456789012:log-group:aws-waf-logs-mock" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:us-east-1:123456789012:key/mock" }
  }
}
mock_provider "random" {}

override_resource {
  target = module.alarms.aws_sns_topic.this["page"]
  values = { arn = "arn:aws:sns:ap-south-1:123456789012:notifex-staging-alerts-page" }
}
override_resource {
  target = module.alarms.aws_sns_topic.this["ticket"]
  values = { arn = "arn:aws:sns:ap-south-1:123456789012:notifex-staging-alerts-ticket" }
}

variables {
  env            = "staging"
  email_domain   = "mail.example.test"
  domain         = "staging.example.test"
  domain_zone_id = "Z123"
  core_image     = "123456789012.dkr.ecr.ap-south-1.amazonaws.com/notifex-staging/core@sha256:1111111111111111111111111111111111111111111111111111111111111111"
  web_image      = "123456789012.dkr.ecr.ap-south-1.amazonaws.com/notifex-staging/web@sha256:2222222222222222222222222222222222222222222222222222222222222222"
  otel_image     = "public.ecr.aws/aws-observability/aws-otel-collector@sha256:3333333333333333333333333333333333333333333333333333333333333333"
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

run "compute_and_edge" {
  command = apply
  variables { stage = "prod" }
  assert {
    condition     = toset(keys(module.db.client_security_group_ids)) == toset(["api", "dispatcher", "scheduler", "migrate", "tunnel"])
    error_message = "Postgres admits exactly the four database clients and the tunnel; not web, not the egress proxy."
  }
  assert {
    condition     = output.ecs.egress_proxy_addr == "egress.staging.notifex.internal:3128"
    error_message = "The dispatcher's proxy address is the egress service's private name."
  }
  assert {
    condition     = module.ecs.containers.migrate[0].command == ["/app/migrate", "up"]
    error_message = "The migrate one-off task runs migrate up."
  }
  assert {
    condition     = output.hosts.app == "app.staging.example.test" && output.hosts.grpc == "grpc.staging.example.test"
    error_message = "Hosts derive from the domain."
  }
  assert {
    condition     = module.ecs.containers.scheduler[0].environment[0].name != "" && length([for e in module.ecs.containers.scheduler[0].environment : e if e.name == "DATABASE_SYSTEM_URL"]) == 0
    error_message = "The scheduler still has no system URL once composed."
  }
}

# Alerting composed (ADR-019 slice 9): the alarms that existed before slice
# 9 had no topic to notify; every alarm now has one.
run "alerting" {
  command = apply
  variables { stage = "prod" }
  assert {
    condition     = alltrue([for a in values(module.queues.dlq_alarms) : length(a.alarm_actions) == 1]) && alltrue([for a in values(module.queues.age_alarms) : length(a.alarm_actions) == 1])
    error_message = "Every queue alarm notifies a topic."
  }
  assert {
    condition     = length(module.queues.age_alarms) == 2 * length(module.queues.dlq_alarms)
    error_message = "Each queue has a ticket and a page age alarm."
  }
  assert {
    condition     = module.messaging.sms_spend_alarms["90"].alarm_actions == toset([output.alert_topics.page]) && module.messaging.sms_spend_alarms["70"].alarm_actions == toset([output.alert_topics.ticket])
    error_message = "SMS spend: a ticket at 70% of the limit, a page at 90% (SNS stops at the limit)."
  }
  assert {
    condition     = alltrue([for a in values(module.queues.dlq_alarms) : a.alarm_actions == toset([output.alert_topics.page])])
    error_message = "DLQ alarms page, once composed."
  }
  assert {
    condition     = output.alert_topics.page != "" && output.alert_topics.ticket != ""
    error_message = "The environment exposes both alert topics for subscription."
  }
  assert {
    condition     = length(module.ecs.containers.api) == 2 && module.ecs.containers.api[1].image == var.otel_image
    error_message = "The collector image reaches the sidecars."
  }
  assert {
    condition     = strcontains(module.ecs.containers.scheduler[1].environment[0].value, "namespace: Notifex/staging")
    error_message = "Sidecars write to the environment's namespace, which the alarms read."
  }
}

run "unknown_stage_is_refused" {
  command = plan
  variables { stage = "staging" }
  expect_failures = [var.stage]
}
