# Task and execution roles per service (docs/10 §3, ADR-019 slices 3-5).
# Policies are built with jsonencode, not data sources, so terraform test
# can assert their content offline.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

locals {
  services = ["api", "dispatcher", "scheduler", "migrate", "tunnel"]
  # Services with no task role at all, so no AWS credentials in the task:
  # the console and the egress proxy (ADR-019 slice 6). They get an
  # execution role only, to pull the image and ship logs.
  execution_only = ["web", "egress"]

  dispatch_queues = values(var.dispatch_queue_arns)
  # Every service that touches a queue resolves its URL and reads attributes.
  queue_lookup = {
    Sid      = "ResolveQueues"
    Effect   = "Allow"
    Action   = ["sqs:GetQueueUrl", "sqs:GetQueueAttributes"]
    Resource = concat(local.dispatch_queues, [var.receipts_queue_arn])
  }
  produce = {
    Sid      = "PublishDispatch"
    Effect   = "Allow"
    Action   = ["sqs:SendMessage"] # SendMessageBatch is authorized as SendMessage
    Resource = local.dispatch_queues
  }
  # SSE-KMS on the queues: producers need a data key, consumers decrypt.
  queue_key_produce = {
    Sid      = "QueueKeyProduce"
    Effect   = "Allow"
    Action   = ["kms:GenerateDataKey"]
    Resource = [var.sqs_kms_key_arn]
  }
  queue_key_consume = {
    Sid      = "QueueKeyConsume"
    Effect   = "Allow"
    Action   = ["kms:Decrypt"]
    Resource = [var.sqs_kms_key_arn]
  }

  # Tenant-data key: every grant is conditioned on the purpose in the
  # encryption context (ADR-019 §4).
  describe_key = {
    Sid      = "DescribeTenantKey"
    Effect   = "Allow"
    Action   = ["kms:DescribeKey"]
    Resource = [var.tenant_data_key_arn]
  }
  key_use = { for k, v in {
    generate_dek  = ["kms:GenerateDataKey", "tenant-dek"]
    decrypt_dek   = ["kms:Decrypt", "tenant-dek"]
    generate_totp = ["kms:GenerateDataKey", "operator-totp"]
    decrypt_totp  = ["kms:Decrypt", "operator-totp"]
    } : k => {
    Sid       = replace(title(replace(k, "_", " ")), " ", "")
    Effect    = "Allow"
    Action    = [v[0]]
    Resource  = [var.tenant_data_key_arn]
    Condition = { StringEquals = { "kms:EncryptionContext:purpose" = v[1] } }
  } }

  # The ADOT sidecar (ADR-019 slice 9) uses the task role: embedded metrics
  # to the one metrics log group, traces to X-Ray. X-Ray has no
  # resource-level permissions, so its two write actions take Resource *.
  metrics_group_arn = "arn:aws:logs:${var.region}:${var.account_id}:log-group:/notifex/${var.name}/metrics"
  telemetry = [
    {
      Sid      = "WriteMetrics"
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:DescribeLogStreams", "logs:PutLogEvents"]
      Resource = [local.metrics_group_arn, "${local.metrics_group_arn}:log-stream:*"]
    },
    {
      Sid      = "SendTraces"
      Effect   = "Allow"
      Action   = ["xray:PutTelemetryRecords", "xray:PutTraceSegments"]
      Resource = ["*"]
    },
  ]

  task_statements = {
    api = concat([
      local.queue_lookup, local.produce, local.queue_key_produce,
      local.describe_key, local.key_use.generate_dek, local.key_use.decrypt_dek, local.key_use.decrypt_totp,
    ], local.telemetry)
    dispatcher = concat([
      local.queue_lookup,
      {
        Sid    = "ConsumeDispatchAndReceipts"
        Effect = "Allow"
        Action = ["sqs:ReceiveMessage", "sqs:DeleteMessage", "sqs:ChangeMessageVisibility"]
        # Batch forms are authorized as these actions.
        Resource = concat(local.dispatch_queues, [var.receipts_queue_arn])
      },
      # Retries and deferrals republish onto the dispatch queues.
      local.produce, local.queue_key_produce, local.queue_key_consume,
      local.describe_key, local.key_use.decrypt_dek,
      {
        Sid      = "SendPlatformEmail"
        Effect   = "Allow"
        Action   = ["ses:SendEmail"]
        Resource = [var.ses_identity_arn_pattern, var.ses_configuration_set_arn]
      },
      {
        # Phone numbers only: publishing to any topic is denied below.
        Sid      = "SendPlatformSMS"
        Effect   = "Allow"
        Action   = ["sns:Publish"]
        Resource = ["*"]
      },
      {
        Sid      = "NoTopicPublish"
        Effect   = "Deny"
        Action   = ["sns:Publish"]
        Resource = ["arn:aws:sns:*:*:*"]
      },
      {
        # BYO SES (ADR-013): the tenant's role trusts Notifex only with the
        # credential's external id; refused without one.
        Sid       = "AssumeTenantSESRoles"
        Effect    = "Allow"
        Action    = ["sts:AssumeRole"]
        Resource  = ["arn:aws:iam::*:role/*"]
        Condition = { Null = { "sts:ExternalId" = "false" } }
      },
    ], local.telemetry)
    scheduler = concat([
      local.queue_lookup, local.produce, local.queue_key_produce,
      local.describe_key, local.key_use.decrypt_dek,
    ], local.telemetry)
    migrate = []
    # The database tunnel: only the Session Manager channel ECS Exec needs.
    # No KMS, no secrets: people bring their own credentials through it
    # (the operator-access role creates operator TOTP secrets).
    tunnel = [{
      Sid    = "ExecChannel"
      Effect = "Allow"
      Action = [
        "ssmmessages:CreateControlChannel", "ssmmessages:CreateDataChannel",
        "ssmmessages:OpenControlChannel", "ssmmessages:OpenDataChannel",
      ]
      Resource = ["*"] # these actions have no resource type
    }]
  }

  # Secrets each service's execution role injects at task start.
  secrets = {
    api = concat(
      [var.secret_arns["db/app-login"], var.secret_arns["db/system-login"],
      var.secret_arns["app/api-key-pepper"], var.secret_arns["app/recipient-hash-key"]],
      [for k, v in var.secret_arns : v if startswith(k, "oauth/")],
    )
    dispatcher = [var.secret_arns["db/app-login"], var.secret_arns["db/system-login"]]
    scheduler  = [var.secret_arns["db/scheduler-login"], var.secret_arns["app/recipient-hash-key"]]
    tunnel     = []
    migrate = [
      var.db_master_secret_arn,
      var.secret_arns["db/app-login"], var.secret_arns["db/system-login"], var.secret_arns["db/scheduler-login"],
    ]
  }

  trust = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ecs-tasks.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = { StringEquals = { "aws:SourceAccount" = var.account_id } }
    }]
  })

  task_policies = {
    for s, st in local.task_statements : s => jsonencode({ Version = "2012-10-17", Statement = st }) if length(st) > 0
  }
  execution_policies = {
    for s in local.services : s => jsonencode({
      Version = "2012-10-17"
      Statement = [
        {
          Sid      = "ReadOwnSecrets"
          Effect   = "Allow"
          Action   = ["secretsmanager:GetSecretValue"]
          Resource = local.secrets[s]
        },
        {
          Sid       = "DecryptSecrets"
          Effect    = "Allow"
          Action    = ["kms:Decrypt"]
          Resource  = [var.secrets_kms_key_arn]
          Condition = { StringEquals = { "kms:ViaService" = "secretsmanager.${var.region}.amazonaws.com" } }
        },
      ]
    }) if length(local.secrets[s]) > 0
  }
}

resource "aws_iam_role" "task" {
  for_each           = toset(local.services)
  name               = "${var.name}-${each.key}-task"
  assume_role_policy = local.trust
}

resource "aws_iam_role_policy" "task" {
  for_each = local.task_policies
  name     = "${each.key}-task"
  role     = aws_iam_role.task[each.key].id
  policy   = each.value
}

resource "aws_iam_role" "execution" {
  for_each           = toset(concat(local.services, local.execution_only))
  name               = "${var.name}-${each.key}-execution"
  assume_role_policy = local.trust
}

# Image pull and log delivery.
resource "aws_iam_role_policy_attachment" "execution" {
  for_each   = toset(concat(local.services, local.execution_only))
  role       = aws_iam_role.execution[each.key].name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy"
}

resource "aws_iam_role_policy" "execution" {
  for_each = local.execution_policies
  name     = "${each.key}-secrets"
  role     = aws_iam_role.execution[each.key].id
  policy   = each.value
}
