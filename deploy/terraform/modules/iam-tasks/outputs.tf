output "task_role_arns" {
  description = "Task role ARNs by service."
  value       = { for k, r in aws_iam_role.task : k => r.arn }
}

output "execution_role_arns" {
  description = "Execution role ARNs by service."
  value       = { for k, r in aws_iam_role.execution : k => r.arn }
}

output "task_policies" {
  description = "Task policy documents by service (for review and tests)."
  value       = local.task_policies
}

output "execution_policies" {
  description = "Execution policy documents by service (for review and tests)."
  value       = local.execution_policies
}
