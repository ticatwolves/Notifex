output "stage" {
  description = "The resolved stage settings."
  value       = local.stage
}

output "network" {
  description = "VPC, subnets and egress IPs."
  value = {
    vpc_id              = module.network.vpc_id
    vpc_cidr            = module.network.vpc_cidr
    public_subnet_ids   = module.network.public_subnet_ids
    private_subnet_ids  = module.network.private_subnet_ids
    database_subnet_ids = module.network.database_subnet_ids
    egress_ips          = module.network.egress_ips
  }
}

output "db_security_group_id" {
  description = "Postgres security group; slice 6 adds the services' ingress."
  value       = module.db.security_group_id
}

output "ecr_repository_urls" {
  description = "Image repositories."
  value       = module.ecr.repository_urls
}

output "task_role_arns" {
  description = "Task roles by service."
  value       = module.iam.task_role_arns
}

output "execution_role_arns" {
  description = "Execution roles by service."
  value       = module.iam.execution_role_arns
}

output "service_env" {
  description = "Plain environment per service (merge common with the service's own)."
  value       = local.service_env
}

output "service_secrets" {
  description = "Secret references per service, as ECS task definition secrets."
  value       = local.service_secrets
}

output "logs_kms_key_arn" {
  description = "CMK for service log groups."
  value       = module.keys.key_arns["logs"]
}

output "hosts" {
  description = "Public hostnames (CloudFront)."
  value       = module.edge.hosts
}

output "ecs" {
  description = "Cluster, task security groups and task definitions (migrate and the database tunnel run as one-off tasks)."
  value = {
    cluster              = module.ecs.cluster_name
    security_group_ids   = module.ecs.security_group_ids
    task_definition_arns = module.ecs.task_definition_arns
    egress_proxy_addr    = module.ecs.egress_proxy_addr
  }
}

output "alert_topics" {
  description = "Alert topics to subscribe on-call to (docs/runbooks/alerts.md): page and ticket."
  value       = { page = module.alarms.page_topic_arn, ticket = module.alarms.ticket_topic_arn }
}

output "operator_access" {
  description = "What deploy/8b/db-tunnel.sh, operator.sh and psql.sh need. No secrets: ids and ARNs only."
  value = {
    role_arn     = module.operator_access.role_arn
    cluster      = module.ecs.cluster_name
    tunnel       = module.ecs.tunnel
    db_instance  = module.db.identifier
    db_address   = module.db.address
    db_port      = module.db.port
    app_login    = module.keys.secret_arns["db/app-login"]
    system_login = module.keys.secret_arns["db/system-login"]
    kms_key_id   = module.keys.tenant_data_alias
  }
}
