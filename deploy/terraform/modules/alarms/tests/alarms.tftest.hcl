# SLO alarms and alert routing (ADR-019 slice 9).
mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-south-1" }
  }
}

# Distinct ARN-shaped topic ARNs, so routing assertions can tell them apart.
override_resource {
  target = aws_sns_topic.this["page"]
  values = { arn = "arn:aws:sns:ap-south-1:123456789012:notifex-staging-alerts-page" }
}
override_resource {
  target = aws_sns_topic.this["ticket"]
  values = { arn = "arn:aws:sns:ap-south-1:123456789012:notifex-staging-alerts-ticket" }
}

variables {
  name              = "notifex-staging"
  kms_key_arn       = "arn:aws:kms:ap-south-1:123456789012:key/alerts"
  metrics_namespace = "Notifex/staging"
  alb_arn_suffix    = "app/notifex-staging/abc"
  api_target_groups = { rest = "targetgroup/notifex-staging-api-rest/1", grpc = "targetgroup/notifex-staging-api-grpc/2" }
  db_instance_id    = "notifex-staging"
  cluster_name      = "notifex-staging"
}

run "routing" {
  command = apply
  assert {
    condition = alltrue([for a in concat(values(aws_cloudwatch_metric_alarm.this), values(aws_cloudwatch_metric_alarm.error_rate)) : (
      length(a.alarm_actions) == 1 && a.alarm_actions == a.ok_actions &&
      contains([aws_sns_topic.this["page"].arn, aws_sns_topic.this["ticket"].arn], tolist(a.alarm_actions)[0])
    )])
    error_message = "Every alarm notifies exactly one topic, page or ticket, on alarm and on recovery."
  }
  assert {
    condition = toset(output.alarms.page) == toset([for k in [
      "accept-latency-p99-rest", "accept-latency-p99-grpc",
      "api-no-healthy-targets-rest", "api-no-healthy-targets-grpc",
      "outbox-lag", "scheduler-no-leader", "egress-not-running", "db-cpu", "db-free-storage", "db-connections",
      "dek-unwrap-errors-api", "dek-unwrap-errors-dispatcher", "dek-unwrap-errors-scheduler",
    ] : "notifex-staging-${k}"])
    error_message = "The paging set is exactly the SLO breaches and outages (changing it is a decision: update docs/runbooks/alerts.md)."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.error_rate["api-error-rate"].alarm_actions == toset([aws_sns_topic.this["page"].arn]) && aws_cloudwatch_metric_alarm.error_rate["error-budget-fast-burn"].alarm_actions == toset([aws_sns_topic.this["page"].arn]) && aws_cloudwatch_metric_alarm.error_rate["error-budget-slow-burn"].alarm_actions == toset([aws_sns_topic.this["ticket"].arn])
    error_message = "Error rate and fast burn page; slow burn is a ticket."
  }
  assert {
    condition     = alltrue([for t in aws_sns_topic.this : t.kms_master_key_id == var.kms_key_arn])
    error_message = "Alert topics are encrypted with the alerts CMK."
  }
  assert {
    condition = alltrue([for k, p in aws_sns_topic_policy.this : (
      strcontains(p.policy, "\"aws:SourceArn\":\"arn:aws:cloudwatch:ap-south-1:123456789012:alarm:notifex-staging-*\"") &&
      strcontains(p.policy, "\"aws:SourceAccount\":\"123456789012\"") &&
      strcontains(p.policy, "\"aws:SecureTransport\":\"false\"")
    )])
    error_message = "Only this environment's alarms may publish, over TLS."
  }
}

run "slo_thresholds" {
  command = apply
  assert {
    condition     = alltrue([for k, a in aws_cloudwatch_metric_alarm.this : a.extended_statistic == "p99" && a.threshold == 0.1 && a.period == 60 && a.evaluation_periods == 5 if startswith(k, "accept-latency-p99-")])
    error_message = "Accept latency: p99 above 100 ms for 5 minutes (docs/07)."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["outbox-lag"].threshold == 5
    error_message = "Outbox lag: 5 s (docs/07 p99)."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.error_rate["api-error-rate"].threshold == 1 && aws_cloudwatch_metric_alarm.error_rate["api-error-rate"].evaluation_periods == 5
    error_message = "Error rate: above 1% for 5 minutes."
  }
  assert {
    condition     = abs(aws_cloudwatch_metric_alarm.error_rate["error-budget-fast-burn"].threshold - 1.44) < 0.0001 && abs(aws_cloudwatch_metric_alarm.error_rate["error-budget-slow-burn"].threshold - 0.6) < 0.0001
    error_message = "Burn rates for a 99.9% target: 14.4x (1.44%) over 1 h, 6x (0.6%) over 6 h."
  }
  assert {
    condition     = [for q in aws_cloudwatch_metric_alarm.error_rate["error-budget-slow-burn"].metric_query : q.metric[0].period if q.id == "r0"][0] == 21600
    error_message = "The slow burn is measured over 6 hours."
  }
  assert {
    condition = alltrue([for a in values(aws_cloudwatch_metric_alarm.error_rate) : (
      length([for q in a.metric_query : q if q.id != "rate"]) == 4 &&
      one([for q in a.metric_query : q.expression if q.id == "rate"]) == "IF((FILL(r0, 0) + FILL(r1, 0)) > 0, 100 * (FILL(e0, 0) + FILL(e1, 0)) / (FILL(r0, 0) + FILL(r1, 0)), 0)"
    )])
    error_message = "Availability counts 5xx over requests across both api target groups (REST and gRPC); no requests is no error."
  }
  assert {
    condition     = alltrue([for k in ["metrics-missing-api", "metrics-missing-dispatcher", "metrics-missing-scheduler", "egress-not-running"] : aws_cloudwatch_metric_alarm.this[k].treat_missing_data == "breaching"])
    error_message = "Silence is an alarm for the pipeline and egress checks; the sidecar alarms treat missing data as OK because these cover it."
  }
}

run "every_alarm_has_a_runbook" {
  command = apply
  assert {
    condition = alltrue([for k in concat(keys(aws_cloudwatch_metric_alarm.this), keys(aws_cloudwatch_metric_alarm.error_rate)) : (
      strcontains(file("${path.module}/../../../../docs/runbooks/alerts.md"), "<a id=\"${replace(replace(k, "-rest", ""), "-grpc", "")}\"></a>")
    )])
    error_message = "Every alarm has an anchored section in docs/runbooks/alerts.md (per-target-group alarms share one)."
  }
  assert {
    condition     = alltrue([for k, a in aws_cloudwatch_metric_alarm.this : strcontains(a.alarm_description, "Runbook: docs/runbooks/alerts.md#")])
    error_message = "Every alarm description points to its runbook section."
  }
}

run "thresholds_are_tunable" {
  command = apply
  variables {
    slo = { accept_p99_seconds = 0.25, availability_target = 99.5 }
  }
  assert {
    condition     = alltrue([for k, a in aws_cloudwatch_metric_alarm.this : a.threshold == 0.25 if startswith(k, "accept-latency-p99-")])
    error_message = "The latency threshold follows var.slo."
  }
  assert {
    condition     = abs(aws_cloudwatch_metric_alarm.error_rate["error-budget-fast-burn"].threshold - 7.2) < 0.0001
    error_message = "Burn thresholds follow the availability target (14.4 x 0.5%)."
  }
}
