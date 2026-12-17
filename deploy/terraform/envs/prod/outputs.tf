output "foundation" {
  description = "Everything slice 6 needs from the foundation."
  value = {
    stage               = module.foundation.stage
    network             = module.foundation.network
    ecr                 = module.foundation.ecr_repository_urls
    task_role_arns      = module.foundation.task_role_arns
    execution_role_arns = module.foundation.execution_role_arns
    service_env         = module.foundation.service_env
    service_secrets     = module.foundation.service_secrets
  }
}

output "deploy" {
  description = "What .github/workflows/deploy.yml reads: where to run migrate and what to smoke-test."
  value = {
    cluster                 = module.foundation.ecs.cluster
    migrate_task_definition = module.foundation.ecs.task_definition_arns["migrate"]
    migrate_security_group  = module.foundation.ecs.security_group_ids["migrate"]
    private_subnet_ids      = module.foundation.network.private_subnet_ids
    services                = ["api", "dispatcher", "scheduler", "egress", "web"]
    hosts                   = module.foundation.hosts
    ecr                     = module.foundation.ecr_repository_urls
    images                  = { core = var.core_image, web = var.web_image } # what the plan workflow re-plans with
  }
}

output "alert_topics" {
  description = "Alert topics to subscribe on-call to: page and ticket (docs/runbooks/alerts.md)."
  value       = module.foundation.alert_topics
}

output "operator_access" {
  description = "For deploy/8b/db-tunnel.sh, operator.sh and psql.sh (no secrets)."
  value       = module.foundation.operator_access
}
