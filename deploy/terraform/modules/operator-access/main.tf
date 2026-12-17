# The role people assume to reach the private database from their own
# terminal (ADR-011 amendment, 2026-12-17): start the tunnel task, port-forward
# to RDS through ECS Exec, and run cmd/operator or psql locally. It replaces
# the operator ECS task, whose stdout (the TOTP enrollment URI) would have
# gone to CloudWatch. Every assumption needs MFA, and CloudTrail records
# RunTask, ExecuteCommand and StartSession with the caller.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

locals {
  task_arns = "arn:aws:ecs:${var.region}:${var.account_id}:task/${var.cluster_name}/*"

  statements = [
    {
      Sid       = "StartTunnel"
      Effect    = "Allow"
      Action    = ["ecs:RunTask"]
      Resource  = ["arn:aws:ecs:${var.region}:${var.account_id}:task-definition/${var.tunnel_family}:*"]
      Condition = { ArnEquals = { "ecs:cluster" = var.cluster_arn } }
    },
    {
      Sid       = "PassTunnelRoles"
      Effect    = "Allow"
      Action    = ["iam:PassRole"]
      Resource  = var.tunnel_role_arns
      Condition = { StringEquals = { "iam:PassedToService" = "ecs-tasks.amazonaws.com" } }
    },
    {
      Sid       = "WatchAndStopTasks"
      Effect    = "Allow"
      Action    = ["ecs:DescribeTasks", "ecs:StopTask"]
      Resource  = [local.task_arns]
      Condition = { ArnEquals = { "ecs:cluster" = var.cluster_arn } }
    },
    {
      # Exec only into the tunnel container: never into a service.
      Sid       = "ExecIntoTunnel"
      Effect    = "Allow"
      Action    = ["ecs:ExecuteCommand"]
      Resource  = [var.cluster_arn, local.task_arns]
      Condition = { StringEquals = { "ecs:container-name" = "tunnel" } }
    },
    {
      # Port forwarding only: no shell document.
      Sid    = "PortForward"
      Effect = "Allow"
      Action = ["ssm:StartSession"]
      Resource = [
        local.task_arns,
        "arn:aws:ssm:${var.region}::document/AWS-StartPortForwardingSessionToRemoteHost",
      ]
    },
    {
      Sid      = "OwnSessions"
      Effect   = "Allow"
      Action   = ["ssm:TerminateSession", "ssm:ResumeSession"]
      Resource = ["arn:aws:ssm:${var.region}:${var.account_id}:session/$${aws:userid}-*"]
    },
    {
      Sid      = "FindDatabase"
      Effect   = "Allow"
      Action   = ["rds:DescribeDBInstances"]
      Resource = [var.db_instance_arn]
    },
    {
      # The same two logins the api uses: RLS applies to the app login.
      Sid      = "ReadAppLogins"
      Effect   = "Allow"
      Action   = ["secretsmanager:GetSecretValue"]
      Resource = var.login_secret_arns
    },
    {
      Sid       = "DecryptLogins"
      Effect    = "Allow"
      Action    = ["kms:Decrypt"]
      Resource  = [var.secrets_kms_key_arn]
      Condition = { StringEquals = { "kms:ViaService" = "secretsmanager.${var.region}.amazonaws.com" } }
    },
    {
      Sid      = "DescribeTenantKey"
      Effect   = "Allow"
      Action   = ["kms:DescribeKey"]
      Resource = [var.tenant_data_key_arn]
    },
    {
      # Seal new operators' TOTP secrets; nothing else on this key.
      Sid       = "SealOperatorTOTP"
      Effect    = "Allow"
      Action    = ["kms:GenerateDataKey"]
      Resource  = [var.tenant_data_key_arn]
      Condition = { StringEquals = { "kms:EncryptionContext:purpose" = "operator-totp" } }
    },
  ]
}

resource "aws_iam_role" "this" {
  name                 = "${var.name}-operator-access"
  description          = "Database tunnel, cmd/operator and psql from a person's terminal (docs/runbooks/phase-8b.md)"
  max_session_duration = 3600
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = "arn:aws:iam::${var.account_id}:root" }
      Action    = "sts:AssumeRole"
      Condition = { Bool = { "aws:MultiFactorAuthPresent" = "true" } }
    }]
  })
}

resource "aws_iam_role_policy" "this" {
  name   = "operator-access"
  role   = aws_iam_role.this.id
  policy = jsonencode({ Version = "2012-10-17", Statement = local.statements })
}
