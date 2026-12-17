output "cluster_name" {
  description = "ECS cluster name."
  value       = aws_ecs_cluster.this.name
}

output "security_group_ids" {
  description = "Task security groups by service."
  value       = { for k, sg in aws_security_group.svc : k => sg.id }
}

output "task_definition_arns" {
  description = "Task definition ARNs (migrate and operator run as one-off tasks)."
  value       = merge({ for k, t in aws_ecs_task_definition.go : k => t.arn }, { web = aws_ecs_task_definition.web.arn })
}

output "containers" {
  description = "Container definitions by service (for review and tests)."
  value       = merge(local.go_containers, { web = local.web_container })
}

output "egress_proxy_addr" {
  description = "The egress proxy's address for the dispatcher."
  value       = local.egress
}

output "metrics_log_group" {
  description = "Log group the telemetry sidecars write embedded metrics to (IAM scopes PutLogEvents to it)."
  value       = aws_cloudwatch_log_group.metrics.name
}
