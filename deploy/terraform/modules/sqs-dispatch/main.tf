# Dispatch queues, one per channel, and the SES receipts queue, each with a
# DLQ (ADR-004, docs/10 §6). Names match the services' defaults:
# notifex-<env>-dispatch-<channel> and notifex-<env>-receipts-ses.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

locals {
  queues = merge(
    { for c in var.channels : "dispatch-${c}" => { kind = "dispatch" } },
    { "receipts-ses" = { kind = "receipts" } },
  )
}

resource "aws_sqs_queue" "dlq" {
  for_each                          = local.queues
  name                              = "notifex-${var.env}-${each.key}-dlq"
  message_retention_seconds         = 14 * 24 * 3600
  kms_master_key_id                 = var.kms_key_arn
  kms_data_key_reuse_period_seconds = 300
}

resource "aws_sqs_queue" "this" {
  for_each                   = local.queues
  name                       = "notifex-${var.env}-${each.key}"
  visibility_timeout_seconds = 60 # > p99 vendor latency; extended by heartbeat
  receive_wait_time_seconds  = 20
  # Messages carry ids only and are re-creatable from Postgres (ADR-004).
  message_retention_seconds         = 4 * 24 * 3600
  kms_master_key_id                 = var.kms_key_arn
  kms_data_key_reuse_period_seconds = 300
  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.dlq[each.key].arn
    maxReceiveCount     = 5 # deferrals republish, so they never count (ADR-019 §3)
  })
}

resource "aws_sqs_queue_redrive_allow_policy" "dlq" {
  for_each  = local.queues
  queue_url = aws_sqs_queue.dlq[each.key].id
  redrive_allow_policy = jsonencode({
    redrivePermission = "byQueue"
    sourceQueueArns   = [aws_sqs_queue.this[each.key].arn]
  })
}

# Dispatch queues refuse anything but TLS. The receipts queue's policy also
# admits SNS, so it lives in the messaging module.
resource "aws_sqs_queue_policy" "dispatch" {
  for_each  = { for k, v in local.queues : k => v if v.kind == "dispatch" }
  queue_url = aws_sqs_queue.this[each.key].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "DenyInsecureTransport"
      Effect    = "Deny"
      Principal = "*"
      Action    = "sqs:*"
      Resource  = aws_sqs_queue.this[each.key].arn
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
}

resource "aws_cloudwatch_metric_alarm" "dlq" {
  for_each            = local.queues
  alarm_name          = "notifex-${var.env}-${each.key}-dlq-not-empty"
  alarm_description   = "Messages reached the DLQ. Runbook: docs/runbooks/dlq.md"
  namespace           = "AWS/SQS"
  metric_name         = "ApproximateNumberOfMessagesVisible"
  dimensions          = { QueueName = aws_sqs_queue.dlq[each.key].name }
  statistic           = "Maximum"
  period              = 60
  evaluation_periods  = 1
  comparison_operator = "GreaterThanThreshold"
  threshold           = 0
  treat_missing_data  = "notBreaching"
  alarm_actions       = var.page_topic_arns
  ok_actions          = var.page_topic_arns
}

# Queue age is the dispatch-lag SLO (docs/07: p99 < 30 s at steady state):
# a ticket above the SLO, a page when work is minutes behind.
resource "aws_cloudwatch_metric_alarm" "age" {
  for_each            = { for p in setproduct(keys(local.queues), ["ticket", "page"]) : "${p[0]}/${p[1]}" => { queue = p[0], severity = p[1] } }
  alarm_name          = "notifex-${var.env}-${each.value.queue}-oldest-message-age${each.value.severity == "page" ? "-severe" : ""}"
  alarm_description   = "Oldest message older than ${each.value.severity == "page" ? var.age_page_seconds : var.age_alarm_seconds} s for 5 minutes (dispatch-lag SLO, docs/07). Runbook: docs/runbooks/alerts.md#queue-age"
  namespace           = "AWS/SQS"
  metric_name         = "ApproximateAgeOfOldestMessage"
  dimensions          = { QueueName = aws_sqs_queue.this[each.value.queue].name }
  statistic           = "Maximum"
  period              = 60
  evaluation_periods  = 5
  comparison_operator = "GreaterThanThreshold"
  threshold           = each.value.severity == "page" ? var.age_page_seconds : var.age_alarm_seconds
  treat_missing_data  = "notBreaching"
  alarm_actions       = each.value.severity == "page" ? var.page_topic_arns : var.ticket_topic_arns
  ok_actions          = each.value.severity == "page" ? var.page_topic_arns : var.ticket_topic_arns
}
