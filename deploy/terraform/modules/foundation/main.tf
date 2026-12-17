# One environment (ADR-019 §6): network, keys and secrets, Postgres, queues,
# platform messaging, images and IAM (slice 5); ECS services and the
# CloudFront edge (slice 6); alarms, alert topics and the dashboard (slice 9). envs/<env> composes this with its backend,
# stage and the us-east-1 provider CloudFront needs.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = {
      source                = "hashicorp/aws"
      version               = "~> 6.0"
      configuration_aliases = [aws.us_east_1]
    }
  }
}

data "aws_caller_identity" "current" {}
data "aws_region" "current" {}

locals {
  name = "notifex-${var.env}"

  # The stage switch (ADR-019 §6, docs/10 §13, ADR-008).
  stages = {
    alpha = { scheduler_tasks = 1, multi_az = false, nat_mode = "fck-nat", min_tasks = 1, db_class = "db.t4g.small", endpoints = [] }
    beta  = { scheduler_tasks = 1, multi_az = false, nat_mode = "gateway-single", min_tasks = 1, db_class = "db.t4g.medium", endpoints = ["sqs"] }
    prod  = { scheduler_tasks = 2, multi_az = true, nat_mode = "gateway-per-az", min_tasks = 2, db_class = "db.t4g.medium", endpoints = ["sqs", "sns", "kms", "secretsmanager", "logs", "ecr.api", "ecr.dkr"] }
    ga    = { scheduler_tasks = 2, multi_az = true, nat_mode = "gateway-per-az", min_tasks = 2, db_class = "db.m7g.large", endpoints = ["sqs", "sns", "kms", "secretsmanager", "logs", "ecr.api", "ecr.dkr"] }
  }
  stage = local.stages[var.stage]

  metrics_namespace = "Notifex/${var.env}"
}

module "keys" {
  source          = "../secrets-kms"
  name            = local.name
  secret_versions = var.secret_versions
}

module "network" {
  source              = "../network"
  name                = local.name
  cidr                = var.vpc_cidr
  nat_mode            = local.stage.nat_mode
  interface_endpoints = local.stage.endpoints
  logs_kms_key_arn    = module.keys.key_arns["logs"]
}

module "db" {
  source              = "../rds-postgres"
  name                = local.name
  vpc_id              = module.network.vpc_id
  subnet_ids          = module.network.database_subnet_ids
  instance_class      = coalesce(var.db_instance_class, local.stage.db_class)
  multi_az            = local.stage.multi_az
  deletion_protection = var.deletion_protection
  rds_kms_key_arn     = module.keys.key_arns["rds"]
  client_security_group_ids = {
    for s in ["api", "dispatcher", "scheduler", "migrate", "tunnel"] : s => module.ecs.security_group_ids[s]
  }
  secrets_kms_key_arn = module.keys.key_arns["secrets"]
}

module "queues" {
  source            = "../sqs-dispatch"
  env               = var.env
  kms_key_arn       = module.keys.key_arns["sqs"]
  page_topic_arns   = [module.alarms.page_topic_arn]
  ticket_topic_arns = [module.alarms.ticket_topic_arn]
}

module "messaging" {
  source                      = "../messaging"
  name                        = local.name
  account_id                  = data.aws_caller_identity.current.account_id
  region                      = data.aws_region.current.region
  email_domain                = var.email_domain
  route53_zone_id             = var.route53_zone_id
  receipts_queue_arn          = module.queues.receipts_queue_arn
  receipts_queue_url          = module.queues.receipts_queue_url
  sqs_kms_key_arn             = module.keys.key_arns["sqs"]
  logs_kms_key_arn            = module.keys.key_arns["logs"]
  sms_monthly_spend_limit_usd = var.sms_monthly_spend_limit_usd
  page_topic_arns             = [module.alarms.page_topic_arn]
  ticket_topic_arns           = [module.alarms.ticket_topic_arn]
}

module "ecr" {
  source      = "../ecr"
  name        = local.name
  kms_key_arn = module.keys.key_arns["ecr"]
}

module "iam" {
  source                    = "../iam-tasks"
  name                      = local.name
  account_id                = data.aws_caller_identity.current.account_id
  region                    = data.aws_region.current.region
  dispatch_queue_arns       = module.queues.dispatch_queue_arns
  receipts_queue_arn        = module.queues.receipts_queue_arn
  sqs_kms_key_arn           = module.keys.key_arns["sqs"]
  tenant_data_key_arn       = module.keys.key_arns["tenant-data"]
  secrets_kms_key_arn       = module.keys.key_arns["secrets"]
  secret_arns               = module.keys.secret_arns
  db_master_secret_arn      = module.db.master_secret_arn
  ses_identity_arn_pattern  = "arn:aws:ses:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:identity/*"
  ses_configuration_set_arn = module.messaging.configuration_set_arn
}

locals {
  # Connection URLs without passwords; the password comes from the login's
  # secret as DATABASE_PASSWORD / DATABASE_SYSTEM_PASSWORD (ADR-019 slice
  # 5). TLS is verified against the RDS CA bundle, which the image ships
  # (slice 6).
  db_host = "${module.db.address}:${module.db.port}"
  tls     = "sslmode=verify-full&sslrootcert=/etc/ssl/certs/rds-global-bundle.pem"
  db_url  = { for login in ["notifex_app_login", "notifex_system_login", "notifex_scheduler_login", "notifex_admin"] : login => "postgres://${login}@${local.db_host}/notifex?${local.tls}" }

  # Plain environment and secret references per service, for slice 6's task
  # definitions. Secrets are "arn" or "arn:json-key::" as ECS expects.
  service_env = {
    common = {
      NOTIFEX_ENV           = var.env
      AWS_REGION            = data.aws_region.current.region
      NOTIFEX_KMS_KEY_ID    = module.keys.tenant_data_alias
      QUEUE_PREFIX          = "notifex-${var.env}-dispatch-"
      SES_CONFIGURATION_SET = module.messaging.configuration_set
    }
    api        = { DATABASE_URL = local.db_url.notifex_app_login, DATABASE_SYSTEM_URL = local.db_url.notifex_system_login }
    dispatcher = { DATABASE_URL = local.db_url.notifex_app_login, DATABASE_SYSTEM_URL = local.db_url.notifex_system_login, RECEIPTS_QUEUE = module.queues.receipts_queue_name, DISPATCH_ENABLED = "true" }
    scheduler  = { DATABASE_URL = local.db_url.notifex_scheduler_login }
    migrate    = { DATABASE_URL = local.db_url.notifex_admin, MIGRATE_MANAGE_ROLES = "true" }
  }
  service_secrets = {
    api = {
      DATABASE_PASSWORD             = module.keys.secret_arns["db/app-login"]
      DATABASE_SYSTEM_PASSWORD      = module.keys.secret_arns["db/system-login"]
      API_KEY_PEPPER                = module.keys.secret_arns["app/api-key-pepper"]
      RECIPIENT_HASH_KEY            = module.keys.secret_arns["app/recipient-hash-key"]
      OAUTH_GOOGLE_CLIENT_SECRET    = module.keys.secret_arns["oauth/google-client-secret"]
      OAUTH_GITHUB_CLIENT_SECRET    = module.keys.secret_arns["oauth/github-client-secret"]
      OAUTH_MICROSOFT_CLIENT_SECRET = module.keys.secret_arns["oauth/microsoft-client-secret"]
    }
    dispatcher = {
      DATABASE_PASSWORD        = module.keys.secret_arns["db/app-login"]
      DATABASE_SYSTEM_PASSWORD = module.keys.secret_arns["db/system-login"]
    }
    scheduler = {
      DATABASE_PASSWORD  = module.keys.secret_arns["db/scheduler-login"]
      RECIPIENT_HASH_KEY = module.keys.secret_arns["app/recipient-hash-key"]
    }
    migrate = {
      DATABASE_PASSWORD           = "${module.db.master_secret_arn}:password::"
      DB_APP_LOGIN_PASSWORD       = module.keys.secret_arns["db/app-login"]
      DB_SYSTEM_LOGIN_PASSWORD    = module.keys.secret_arns["db/system-login"]
      DB_SCHEDULER_LOGIN_PASSWORD = module.keys.secret_arns["db/scheduler-login"]
    }
  }
}

# People reach the database through the tunnel task with this role
# (ADR-011 amendment, 2026-12-17): cmd/operator and psql run on their own
# terminal, never as an ECS task.
module "operator_access" {
  source              = "../operator-access"
  name                = local.name
  account_id          = data.aws_caller_identity.current.account_id
  region              = data.aws_region.current.region
  cluster_name        = module.ecs.cluster_name
  cluster_arn         = module.ecs.cluster_arn
  tunnel_family       = module.ecs.tunnel.family
  tunnel_role_arns    = [module.iam.task_role_arns["tunnel"], module.iam.execution_role_arns["tunnel"]]
  db_instance_arn     = "arn:aws:rds:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:db:${module.db.identifier}"
  login_secret_arns   = [module.keys.secret_arns["db/app-login"], module.keys.secret_arns["db/system-login"]]
  secrets_kms_key_arn = module.keys.key_arns["secrets"]
  tenant_data_key_arn = module.keys.key_arns["tenant-data"]
}

module "edge" {
  source             = "../edge"
  providers          = { aws = aws, aws.us_east_1 = aws.us_east_1 }
  name               = local.name
  domain             = var.domain
  route53_zone_id    = var.domain_zone_id
  vpc_id             = module.network.vpc_id
  private_subnet_ids = module.network.private_subnet_ids
}

module "ecs" {
  source                = "../ecs-services"
  name                  = local.name
  region                = data.aws_region.current.region
  vpc_id                = module.network.vpc_id
  private_subnet_ids    = module.network.private_subnet_ids
  private_subnet_cidrs  = module.network.private_subnet_cidrs
  egress_subnet_ids     = module.network.egress_subnet_ids
  core_image            = var.core_image
  web_image             = var.web_image
  task_role_arns        = module.iam.task_role_arns
  execution_role_arns   = module.iam.execution_role_arns
  service_env           = local.service_env
  service_secrets       = local.service_secrets
  min_tasks             = local.stage.min_tasks
  scheduler_tasks       = local.stage.scheduler_tasks
  alb_security_group_id = module.edge.alb_security_group_id
  alb_arn_suffix        = module.edge.alb_arn_suffix
  target_groups         = module.edge.target_groups
  db_security_group_id  = module.db.security_group_id
  dispatch_queue_names  = [for c in sort(keys(module.queues.dispatch_queue_arns)) : "notifex-${var.env}-dispatch-${c}"]
  logs_kms_key_arn      = module.keys.key_arns["logs"]
  console_origin        = "https://${module.edge.hosts.app}"
  api_origin            = "https://${module.edge.hosts.api}"
  otel_image            = var.otel_image
  metrics_namespace     = local.metrics_namespace
}

module "alarms" {
  source            = "../alarms"
  name              = local.name
  kms_key_arn       = module.keys.key_arns["alerts"]
  metrics_namespace = local.metrics_namespace
  alb_arn_suffix    = module.edge.alb_arn_suffix
  api_target_groups = { rest = module.edge.target_groups.api_rest.arn_suffix, grpc = module.edge.target_groups.api_grpc.arn_suffix }
  db_instance_id    = module.db.identifier
  cluster_name      = module.ecs.cluster_name
  slo               = var.slo
}
