# SLO alarms, alert routing and the service dashboard (ADR-019 slice 9;
# docs/07 SLOs; docs/runbooks/alerts.md maps every alarm to its runbook).
# Two topics: "page" needs someone now, "ticket" the next working day.
# Subscriptions (email, Slack, PagerDuty) are added by the owner: an email
# subscription needs a manual confirmation, and the endpoints are theirs.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

data "aws_caller_identity" "current" {}
data "aws_region" "current" {}

locals {
  account = data.aws_caller_identity.current.account_id
  region  = data.aws_region.current.region
  runbook = "docs/runbooks/alerts.md"
  ns      = var.metrics_namespace

  # The error budget for accept availability, and the two burn-rate windows
  # (multi-window burn-rate alerting): 14.4x over 1 h spends 2% of a 30-day
  # budget in an hour (page); 6x over 6 h spends 5% in six hours (ticket).
  budget_percent = 100 - var.slo.availability_target

  # Single-metric alarms. Keys become alarm names (prefixed with var.name)
  # and anchors in the runbook index.
  alarms = merge(
    # ---- Accept path (docs/07): measured at the load balancer, per api
    # target group, so the percentiles are CloudWatch's own.
    { for n, s in var.api_target_groups : "accept-latency-p99-${n}" => {
      severity  = "page", description = "Accept latency p99 above ${var.slo.accept_p99_seconds * 1000} ms for 5 minutes (SLO, docs/07)."
      namespace = "AWS/ApplicationELB", metric = "TargetResponseTime", dims = { LoadBalancer = var.alb_arn_suffix, TargetGroup = s }
      stat      = null, extended = "p99", period = 60, evals = 5, op = "GreaterThanThreshold", threshold = var.slo.accept_p99_seconds, missing = "notBreaching"
    } },
    { for n, s in var.api_target_groups : "api-no-healthy-targets-${n}" => {
      severity  = "page", description = "No healthy api task behind the load balancer: accepts fail."
      namespace = "AWS/ApplicationELB", metric = "HealthyHostCount", dims = { LoadBalancer = var.alb_arn_suffix, TargetGroup = s }
      stat      = "Minimum", extended = null, period = 60, evals = 2, op = "LessThanThreshold", threshold = 1, missing = "breaching"
    } },
    {
      # ---- Pipeline, from the telemetry sidecars.
      outbox-lag = {
        severity  = "page", description = "Outbox rows waiting longer than ${var.slo.outbox_lag_seconds} s to reach SQS (SLO, docs/07): the fast path and the relay are both behind."
        namespace = local.ns, metric = "notifex_outbox_lag_seconds", dims = { service = "scheduler" }
        stat      = "Maximum", extended = null, period = 60, evals = 5, op = "GreaterThanThreshold", threshold = var.slo.outbox_lag_seconds, missing = "notBreaching"
      }
      scheduler-no-leader = {
        severity  = "page", description = "No scheduler task holds the leader lock: the relay, scheduled dispatch, retention and partitions are stopped."
        namespace = local.ns, metric = "notifex_scheduler_leader", dims = { service = "scheduler" }
        stat      = "Maximum", extended = null, period = 60, evals = 3, op = "LessThanThreshold", threshold = 1, missing = "notBreaching"
      }
      scheduler-job-failures = {
        severity  = "ticket", description = "A scheduler job failed in the last 15 minutes (it retries on its next run)."
        namespace = local.ns, metric = "notifex_scheduler_job_failures_total", dims = { service = "scheduler" }
        stat      = "Sum", extended = null, period = 900, evals = 1, op = "GreaterThanThreshold", threshold = 0, missing = "notBreaching"
      }
      dispatch-poison = {
        severity  = "ticket", description = "The dispatcher dropped a message it could not parse (poison): a producer bug or a forged message."
        namespace = local.ns, metric = "notifex_queue_poison_total", dims = { service = "dispatcher" }
        stat      = "Sum", extended = null, period = 300, evals = 1, op = "GreaterThanThreshold", threshold = 0, missing = "notBreaching"
      }
    },
    { for t in ["notifications", "notification_events"] : "partition-coverage-${replace(t, "_", "-")}" => {
      severity  = "ticket", description = "Fewer than ${var.slo.partition_coverage_days} days of future partitions for ${t}: inserts fail when they run out."
      namespace = local.ns, metric = "notifex_partition_coverage_days", dims = { service = "scheduler", table = t }
      stat      = "Minimum", extended = null, period = 300, evals = 1, op = "LessThanThreshold", threshold = var.slo.partition_coverage_days, missing = "notBreaching"
    } },
    { for s in ["api", "dispatcher", "scheduler"] : "dek-unwrap-errors-${s}" => {
      severity  = "page", description = "The ${s} failed to unwrap a tenant data key through KMS: that tenant's data can't be read or written."
      namespace = local.ns, metric = "notifex_crypto_dek_unwrap_errors_total", dims = { service = s }
      stat      = "Sum", extended = null, period = 300, evals = 1, op = "GreaterThanThreshold", threshold = 0, missing = "notBreaching"
    } },
    # The metrics pipeline itself: every other sidecar alarm treats missing
    # data as OK, so its loss must alarm here.
    { for s in ["api", "dispatcher", "scheduler"] : "metrics-missing-${s}" => {
      severity  = "ticket", description = "No metrics from the ${s}'s telemetry sidecar for 10 minutes: the sidecar alarms above are blind."
      namespace = local.ns, metric = "notifex_build_info", dims = { service = s }
      stat      = "SampleCount", extended = null, period = 300, evals = 2, op = "LessThanThreshold", threshold = 1, missing = "breaching"
    } },
    {
      # ---- Egress proxy: no sidecar (no task role), so from Container Insights.
      egress-not-running = {
        severity  = "page", description = "No egress proxy task running: webhook and third-party vendor sends fail (SES and SNS unaffected)."
        namespace = "ECS/ContainerInsights", metric = "RunningTaskCount", dims = { ClusterName = var.cluster_name, ServiceName = "egress" }
        stat      = "Minimum", extended = null, period = 60, evals = 3, op = "LessThanThreshold", threshold = 1, missing = "breaching"
      }
      # ---- Database.
      db-cpu = {
        severity  = "page", description = "RDS CPU above ${var.slo.db_cpu_percent}% for 15 minutes."
        namespace = "AWS/RDS", metric = "CPUUtilization", dims = { DBInstanceIdentifier = var.db_instance_id }
        stat      = "Average", extended = null, period = 300, evals = 3, op = "GreaterThanThreshold", threshold = var.slo.db_cpu_percent, missing = "notBreaching"
      }
      db-free-storage = {
        severity  = "page", description = "RDS free storage below ${var.slo.db_free_storage_gib} GiB (autoscaling storage has a ceiling)."
        namespace = "AWS/RDS", metric = "FreeStorageSpace", dims = { DBInstanceIdentifier = var.db_instance_id }
        stat      = "Minimum", extended = null, period = 300, evals = 1, op = "LessThanThreshold", threshold = var.slo.db_free_storage_gib * 1073741824, missing = "notBreaching"
      }
      db-connections = {
        severity  = "page", description = "More than ${var.slo.db_max_connections} database connections for 10 minutes."
        namespace = "AWS/RDS", metric = "DatabaseConnections", dims = { DBInstanceIdentifier = var.db_instance_id }
        stat      = "Maximum", extended = null, period = 300, evals = 2, op = "GreaterThanThreshold", threshold = var.slo.db_max_connections, missing = "notBreaching"
      }
      # ---- Platform email reputation (account level).
      ses-bounce-rate = {
        severity  = "ticket", description = "SES bounce rate above ${var.slo.ses_bounce_rate * 100}% (AWS reviews the account at 5%, pauses sending at 10%)."
        namespace = "AWS/SES", metric = "Reputation.BounceRate", dims = {}
        stat      = "Maximum", extended = null, period = 3600, evals = 1, op = "GreaterThanThreshold", threshold = var.slo.ses_bounce_rate, missing = "notBreaching"
      }
      ses-complaint-rate = {
        severity  = "ticket", description = "SES complaint rate above ${var.slo.ses_complaint_rate * 100}% (AWS reviews the account at 0.1%)."
        namespace = "AWS/SES", metric = "Reputation.ComplaintRate", dims = {}
        stat      = "Maximum", extended = null, period = 3600, evals = 1, op = "GreaterThanThreshold", threshold = var.slo.ses_complaint_rate, missing = "notBreaching"
      }
    },
  )

  # Accept availability (5xx share of api requests), as metric math across
  # the api target groups. No requests means no errors.
  error_rate = {
    api-error-rate = {
      severity    = "page", period = 60, evals = 5, threshold = var.slo.error_rate_percent
      description = "More than ${var.slo.error_rate_percent}% of api requests failing with 5xx for 5 minutes."
    }
    error-budget-fast-burn = {
      severity    = "page", period = 3600, evals = 1, threshold = 14.4 * local.budget_percent
      description = "Accept availability burning its ${var.slo.availability_target}% monthly error budget 14.4x too fast over the last hour (2% of the budget gone)."
    }
    error-budget-slow-burn = {
      severity    = "ticket", period = 21600, evals = 1, threshold = 6 * local.budget_percent
      description = "Accept availability burning its ${var.slo.availability_target}% monthly error budget 6x too fast over the last 6 hours (5% of the budget gone)."
    }
  }
  tg_index = { for i, n in sort(keys(var.api_target_groups)) : i => var.api_target_groups[n] }
}

# ---- Topics

resource "aws_sns_topic" "this" {
  for_each          = toset(["page", "ticket"])
  name              = "${var.name}-alerts-${each.key}"
  kms_master_key_id = var.kms_key_arn
}

resource "aws_sns_topic_policy" "this" {
  for_each = aws_sns_topic.this
  arn      = each.value.arn
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid       = "AccountManages"
        Effect    = "Allow"
        Principal = { AWS = "arn:aws:iam::${local.account}:root" }
        Action    = ["sns:GetTopicAttributes", "sns:SetTopicAttributes", "sns:Subscribe", "sns:ListSubscriptionsByTopic", "sns:Publish"]
        Resource  = each.value.arn
      },
      {
        Sid       = "ThisAccountsAlarmsPublish"
        Effect    = "Allow"
        Principal = { Service = "cloudwatch.amazonaws.com" }
        Action    = "sns:Publish"
        Resource  = each.value.arn
        Condition = {
          StringEquals = { "aws:SourceAccount" = local.account }
          ArnLike      = { "aws:SourceArn" = "arn:aws:cloudwatch:${local.region}:${local.account}:alarm:${var.name}-*" }
        }
      },
      {
        Sid       = "TLSOnly"
        Effect    = "Deny"
        Principal = "*"
        Action    = "sns:Publish"
        Resource  = each.value.arn
        Condition = { Bool = { "aws:SecureTransport" = "false" } }
      },
    ]
  })
}

# ---- Alarms

resource "aws_cloudwatch_metric_alarm" "this" {
  for_each            = local.alarms
  alarm_name          = "${var.name}-${each.key}"
  alarm_description   = "${each.value.description} Runbook: ${local.runbook}#${each.key}"
  namespace           = each.value.namespace
  metric_name         = each.value.metric
  dimensions          = length(each.value.dims) > 0 ? each.value.dims : null
  statistic           = each.value.stat
  extended_statistic  = each.value.extended
  period              = each.value.period
  evaluation_periods  = each.value.evals
  comparison_operator = each.value.op
  threshold           = each.value.threshold
  treat_missing_data  = each.value.missing
  alarm_actions       = [aws_sns_topic.this[each.value.severity].arn]
  ok_actions          = [aws_sns_topic.this[each.value.severity].arn]
}

resource "aws_cloudwatch_metric_alarm" "error_rate" {
  for_each            = local.error_rate
  alarm_name          = "${var.name}-${each.key}"
  alarm_description   = "${each.value.description} Runbook: ${local.runbook}#${each.key}"
  evaluation_periods  = each.value.evals
  comparison_operator = "GreaterThanThreshold"
  threshold           = each.value.threshold
  treat_missing_data  = "notBreaching"
  alarm_actions       = [aws_sns_topic.this[each.value.severity].arn]
  ok_actions          = [aws_sns_topic.this[each.value.severity].arn]

  dynamic "metric_query" {
    for_each = local.tg_index
    content {
      id = "e${metric_query.key}"
      metric {
        namespace   = "AWS/ApplicationELB"
        metric_name = "HTTPCode_Target_5XX_Count"
        dimensions  = { LoadBalancer = var.alb_arn_suffix, TargetGroup = metric_query.value }
        stat        = "Sum"
        period      = each.value.period
      }
    }
  }
  dynamic "metric_query" {
    for_each = local.tg_index
    content {
      id = "r${metric_query.key}"
      metric {
        namespace   = "AWS/ApplicationELB"
        metric_name = "RequestCount"
        dimensions  = { LoadBalancer = var.alb_arn_suffix, TargetGroup = metric_query.value }
        stat        = "Sum"
        period      = each.value.period
      }
    }
  }
  metric_query {
    id          = "rate"
    label       = "5xx share of api requests (%)"
    return_data = true
    expression = format("IF((%s) > 0, 100 * (%s) / (%s), 0)",
      join(" + ", [for i, _ in local.tg_index : "FILL(r${i}, 0)"]),
      join(" + ", [for i, _ in local.tg_index : "FILL(e${i}, 0)"]),
      join(" + ", [for i, _ in local.tg_index : "FILL(r${i}, 0)"]),
    )
  }
}

# ---- Dashboard: the same signals, one screen.

resource "aws_cloudwatch_dashboard" "this" {
  dashboard_name = var.name
  dashboard_body = jsonencode({
    widgets = [
      { type = "alarm", x = 0, y = 0, width = 24, height = 4, properties = {
        title  = "Alarms"
        alarms = concat([for a in aws_cloudwatch_metric_alarm.this : a.arn], [for a in aws_cloudwatch_metric_alarm.error_rate : a.arn])
      } },
      { type = "metric", x = 0, y = 4, width = 12, height = 6, properties = {
        title       = "Accept latency p99 (s)", region = local.region, view = "timeSeries", stat = "p99", period = 60
        metrics     = [for s in values(var.api_target_groups) : ["AWS/ApplicationELB", "TargetResponseTime", "LoadBalancer", var.alb_arn_suffix, "TargetGroup", s]]
        annotations = { horizontal = [{ label = "SLO", value = var.slo.accept_p99_seconds }] }
      } },
      { type = "metric", x = 12, y = 4, width = 12, height = 6, properties = {
        title = "Api requests and 5xx", region = local.region, view = "timeSeries", stat = "Sum", period = 60
        metrics = flatten([for s in values(var.api_target_groups) : [
          ["AWS/ApplicationELB", "RequestCount", "LoadBalancer", var.alb_arn_suffix, "TargetGroup", s],
          ["AWS/ApplicationELB", "HTTPCode_Target_5XX_Count", "LoadBalancer", var.alb_arn_suffix, "TargetGroup", s],
        ]])
      } },
      { type = "metric", x = 0, y = 10, width = 12, height = 6, properties = {
        title   = "Queue age, oldest message (s)", region = local.region, view = "timeSeries", period = 60
        metrics = [[{ expression = "SEARCH('{AWS/SQS,QueueName} MetricName=\"ApproximateAgeOfOldestMessage\" ${var.name}-dispatch-', 'Maximum', 60)", id = "age", label = "" }]]
      } },
      { type = "metric", x = 12, y = 10, width = 12, height = 6, properties = {
        title = "Outbox lag (s) and scheduler leader", region = local.region, view = "timeSeries", period = 60
        metrics = [
          [local.ns, "notifex_outbox_lag_seconds", "service", "scheduler", { stat = "Maximum" }],
          [local.ns, "notifex_scheduler_leader", "service", "scheduler", { stat = "Maximum", yAxis = "right" }],
        ]
      } },
      { type = "metric", x = 0, y = 16, width = 12, height = 6, properties = {
        title   = "Dispatch outcomes (per minute)", region = local.region, view = "timeSeries", period = 60
        metrics = [[{ expression = "SEARCH('{${local.ns},outcome,service} MetricName=\"notifex_dispatch_outcomes_total\"', 'Sum', 60)", id = "outcomes", label = "" }]]
      } },
      { type = "metric", x = 12, y = 16, width = 12, height = 6, properties = {
        title = "Database", region = local.region, view = "timeSeries", period = 300
        metrics = [
          ["AWS/RDS", "CPUUtilization", "DBInstanceIdentifier", var.db_instance_id, { stat = "Average" }],
          ["AWS/RDS", "DatabaseConnections", "DBInstanceIdentifier", var.db_instance_id, { stat = "Maximum", yAxis = "right" }],
        ]
      } },
    ]
  })
}
