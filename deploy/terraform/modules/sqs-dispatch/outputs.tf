output "dispatch_queue_arns" {
  description = "Dispatch queue ARNs by channel."
  value       = { for k, q in aws_sqs_queue.this : trimprefix(k, "dispatch-") => q.arn if startswith(k, "dispatch-") }
}

output "dispatch_dlq_arns" {
  description = "Dispatch DLQ ARNs by channel."
  value       = { for k, q in aws_sqs_queue.dlq : trimprefix(k, "dispatch-") => q.arn if startswith(k, "dispatch-") }
}

output "receipts_queue_arn" {
  description = "SES receipts queue ARN."
  value       = aws_sqs_queue.this["receipts-ses"].arn
}

output "receipts_queue_url" {
  description = "SES receipts queue URL."
  value       = aws_sqs_queue.this["receipts-ses"].id
}

output "receipts_queue_name" {
  description = "SES receipts queue name (RECEIPTS_QUEUE)."
  value       = aws_sqs_queue.this["receipts-ses"].name
}

output "dlq_alarms" {
  description = "DLQ alarms by channel (alarm name and actions; for tests and the runbook index)."
  value       = { for k, a in aws_cloudwatch_metric_alarm.dlq : k => { name = a.alarm_name, alarm_actions = a.alarm_actions } }
}

output "age_alarms" {
  description = "Queue-age alarms by channel/severity."
  value       = { for k, a in aws_cloudwatch_metric_alarm.age : k => { name = a.alarm_name, alarm_actions = a.alarm_actions } }
}
