output "page_topic_arn" {
  description = "Alerts that need someone now (docs/runbooks/alerts.md)."
  value       = aws_sns_topic.this["page"].arn
}

output "ticket_topic_arn" {
  description = "Alerts for the next working day."
  value       = aws_sns_topic.this["ticket"].arn
}

output "alarms" {
  description = "Alarm names by severity (for review and the runbook index)."
  value = {
    page   = sort([for k, a in local.alarms : "${var.name}-${k}" if a.severity == "page"])
    ticket = sort([for k, a in local.alarms : "${var.name}-${k}" if a.severity == "ticket"])
  }
}
