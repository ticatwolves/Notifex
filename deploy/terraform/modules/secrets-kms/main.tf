# Customer-managed keys and the secrets the services read (docs/10 §10,
# ADR-006, ADR-019 slices 3-5). Generated secrets are ephemeral values
# written write-only: they never appear in a plan or in state.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws    = { source = "hashicorp/aws", version = "~> 6.0" }
    random = { source = "hashicorp/random", version = "~> 3.7" }
  }
}

data "aws_caller_identity" "current" {}
data "aws_region" "current" {}
data "aws_partition" "current" {}

locals {
  account = data.aws_caller_identity.current.account_id
  region  = data.aws_region.current.region
  root    = "arn:${data.aws_partition.current.partition}:iam::${local.account}:root"

  # The account administers every key; services are granted use per key
  # below and, for the tenant-data key, per task role in iam-tasks.
  admin_statement = {
    Sid       = "AccountAdministers"
    Effect    = "Allow"
    Principal = { AWS = local.root }
    Action    = "kms:*"
    Resource  = "*"
  }

  service_statements = {
    rds = []
    # SES publishes events to the encrypted SNS topic, which delivers them
    # to the encrypted receipts queue (ADR-015).
    sqs = [{
      Sid       = "SESAndSNSUseForReceipts"
      Effect    = "Allow"
      Principal = { Service = ["ses.amazonaws.com", "sns.amazonaws.com"] }
      Action    = ["kms:GenerateDataKey", "kms:Decrypt"]
      Resource  = "*"
      Condition = { StringEquals = { "aws:SourceAccount" = local.account } }
    }]
    logs = [{
      Sid       = "CloudWatchLogsInThisAccount"
      Effect    = "Allow"
      Principal = { Service = "logs.${local.region}.amazonaws.com" }
      Action    = ["kms:Encrypt", "kms:Decrypt", "kms:ReEncrypt*", "kms:GenerateDataKey*", "kms:Describe*"]
      Resource  = "*"
      Condition = { ArnLike = { "kms:EncryptionContext:aws:logs:arn" = "arn:${data.aws_partition.current.partition}:logs:${local.region}:${local.account}:*" } }
    }]
    secrets = []
    ecr     = []
    # The alert topics (ADR-019 slice 9): CloudWatch alarms publish to them,
    # which needs a customer-managed key (the AWS-managed SNS key can't be
    # granted to CloudWatch).
    alerts = [{
      Sid       = "CloudWatchAlarmsPublish"
      Effect    = "Allow"
      Principal = { Service = "cloudwatch.amazonaws.com" }
      Action    = ["kms:GenerateDataKey*", "kms:Decrypt"]
      Resource  = "*"
      Condition = { StringEquals = { "aws:SourceAccount" = local.account } }
    }]
    # Per-tenant DEKs (ADR-006); grants are on the task roles, conditioned
    # on kms:EncryptionContext:purpose (docs/10 §3).
    tenant-data = []
  }
}

resource "aws_kms_key" "this" {
  for_each                = local.service_statements
  description             = "${var.name} ${each.key}"
  enable_key_rotation     = true
  deletion_window_in_days = 30
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = concat([local.admin_statement], each.value)
  })
}

resource "aws_kms_alias" "this" {
  for_each      = aws_kms_key.this
  name          = "alias/${var.name}-${each.key}"
  target_key_id = each.value.key_id
}

# ---- Generated secrets

locals {
  generated = {
    # Service logins (ADR-019 slices 4-5). Alphanumeric, so a password never
    # needs escaping where it is used.
    "db/app-login"       = 48
    "db/system-login"    = 48
    "db/scheduler-login" = 48
    # HMAC keys the app reads as base64: 64 alphanumerics is valid base64
    # for 48 bytes. Rotating the pepper invalidates every API key.
    "app/api-key-pepper"     = 64
    "app/recipient-hash-key" = 64
  }
  # Set by people (OAuth apps are registered by hand); empty until then.
  manual = [
    "oauth/google-client-secret",
    "oauth/github-client-secret",
    "oauth/microsoft-client-secret",
    # Read by the deploy workflow's smoke test (an API key of a smoke tenant,
    # created by hand); no service reads it.
    "deploy/smoke-api-key",
  ]
}

ephemeral "random_password" "generated" {
  for_each = local.generated
  length   = each.value
  special  = false
}

resource "aws_secretsmanager_secret" "generated" {
  for_each                = local.generated
  name                    = "${var.name}/${each.key}"
  kms_key_id              = aws_kms_key.this["secrets"].arn
  recovery_window_in_days = var.secret_recovery_days
}

resource "aws_secretsmanager_secret_version" "generated" {
  for_each  = local.generated
  secret_id = aws_secretsmanager_secret.generated[each.key].id
  # Write-only: sent on create and when the version is bumped, never stored.
  # Rotation: bump the version (docs/runbooks/rotate-secrets.md), then run
  # migrate for database logins and redeploy the services.
  secret_string_wo         = ephemeral.random_password.generated[each.key].result
  secret_string_wo_version = lookup(var.secret_versions, each.key, 1)
}

resource "aws_secretsmanager_secret" "manual" {
  for_each                = toset(local.manual)
  name                    = "${var.name}/${each.key}"
  kms_key_id              = aws_kms_key.this["secrets"].arn
  recovery_window_in_days = var.secret_recovery_days
}
