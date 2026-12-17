mock_provider "aws" {}

variables {
  env         = "staging"
  kms_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/sqs"
}

run "every_queue_is_encrypted_with_a_dlq" {
  command = apply
  assert {
    condition     = length(aws_sqs_queue.this) == 8 && length(aws_sqs_queue.dlq) == 8
    error_message = "Seven channels plus receipts, each with a DLQ."
  }
  assert {
    condition     = alltrue([for q in concat(values(aws_sqs_queue.this), values(aws_sqs_queue.dlq)) : q.kms_master_key_id == var.kms_key_arn])
    error_message = "Every queue and DLQ uses SSE-KMS."
  }
  assert {
    condition     = alltrue([for k, q in aws_sqs_queue.this : jsondecode(q.redrive_policy).maxReceiveCount == 5])
    error_message = "maxReceiveCount is 5 on every queue."
  }
  assert {
    condition     = contains(keys(aws_sqs_queue.this), "dispatch-email") && aws_sqs_queue.this["dispatch-email"].name == "notifex-staging-dispatch-email"
    error_message = "Queue names must match the services' default prefix."
  }
  assert {
    condition     = aws_sqs_queue.this["receipts-ses"].name == "notifex-staging-receipts-ses"
    error_message = "Receipts queue name must match RECEIPTS_QUEUE."
  }
  assert {
    condition     = alltrue([for p in aws_sqs_queue_policy.dispatch : jsondecode(p.policy).Statement[0].Condition.Bool["aws:SecureTransport"] == "false" && jsondecode(p.policy).Statement[0].Effect == "Deny"])
    error_message = "Dispatch queues deny insecure transport."
  }
  assert {
    condition     = length(aws_cloudwatch_metric_alarm.dlq) == 8
    error_message = "Every DLQ has an alarm."
  }
}

# Alert routing (ADR-019 slice 9): a DLQ message or a queue minutes behind
# pages; queue age above the SLO is a ticket.
run "alarm_severity" {
  variables {
    page_topic_arns   = ["arn:aws:sns:ap-south-1:123456789012:notifex-staging-alerts-page"]
    ticket_topic_arns = ["arn:aws:sns:ap-south-1:123456789012:notifex-staging-alerts-ticket"]
  }
  assert {
    condition     = alltrue([for a in aws_cloudwatch_metric_alarm.dlq : a.alarm_actions == toset(var.page_topic_arns) && a.ok_actions == toset(var.page_topic_arns)])
    error_message = "DLQ alarms page."
  }
  assert {
    condition = alltrue([for k, a in aws_cloudwatch_metric_alarm.age : (
      endswith(k, "/page") ? (a.alarm_actions == toset(var.page_topic_arns) && a.threshold == 300) : (a.alarm_actions == toset(var.ticket_topic_arns) && a.threshold == 30)
    )]) && length(aws_cloudwatch_metric_alarm.age) == 16
    error_message = "Each queue: a ticket above 30 s (the dispatch-lag SLO) and a page above 300 s."
  }
  assert {
    condition     = alltrue([for a in values(aws_cloudwatch_metric_alarm.dlq) : strcontains(a.alarm_description, "docs/runbooks/dlq.md")]) && alltrue([for a in values(aws_cloudwatch_metric_alarm.age) : strcontains(a.alarm_description, "docs/runbooks/alerts.md#queue-age")])
    error_message = "Queue alarms point to their runbooks."
  }
}
