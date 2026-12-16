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
