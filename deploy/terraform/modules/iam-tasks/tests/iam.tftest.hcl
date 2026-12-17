# Least privilege per docs/10 §3, asserted on the policy documents.
mock_provider "aws" {}

variables {
  name       = "notifex-test"
  account_id = "123456789012"
  region     = "ap-south-1"
  dispatch_queue_arns = {
    email = "arn:aws:sqs:ap-south-1:123456789012:notifex-test-dispatch-email"
    sms   = "arn:aws:sqs:ap-south-1:123456789012:notifex-test-dispatch-sms"
  }
  receipts_queue_arn  = "arn:aws:sqs:ap-south-1:123456789012:notifex-test-receipts-ses"
  sqs_kms_key_arn     = "arn:aws:kms:ap-south-1:123456789012:key/sqs"
  tenant_data_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/tenant"
  secrets_kms_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/secrets"
  secret_arns = {
    "db/app-login"                  = "arn:secret:app-login"
    "db/system-login"               = "arn:secret:system-login"
    "db/scheduler-login"            = "arn:secret:scheduler-login"
    "app/api-key-pepper"            = "arn:secret:pepper"
    "app/recipient-hash-key"        = "arn:secret:recipient"
    "oauth/google-client-secret"    = "arn:secret:google"
    "oauth/github-client-secret"    = "arn:secret:github"
    "oauth/microsoft-client-secret" = "arn:secret:microsoft"
  }
  db_master_secret_arn      = "arn:secret:rds-master"
  ses_identity_arn_pattern  = "arn:aws:ses:ap-south-1:123456789012:identity/*"
  ses_configuration_set_arn = "arn:aws:ses:ap-south-1:123456789012:configuration-set/notifex-test"
}

run "least_privilege" {
  command = apply

  # Decoded statements, flattened per service.
  assert {
    condition = alltrue(flatten([for s, p in local.task_policies : [
      for st in jsondecode(p).Statement : alltrue([for a in st.Action : !strcontains(a, "*")])
    ]]))
    error_message = "No wildcard actions in any task policy."
  }
  assert {
    condition = alltrue(flatten([for s, p in local.task_policies : [
      for st in jsondecode(p).Statement : st.Resource != ["*"] || (st.Action == ["sns:Publish"] && s == "dispatcher") || st.Action == ["xray:PutTelemetryRecords", "xray:PutTraceSegments"] || (s == "tunnel" && alltrue([for a in st.Action : startswith(a, "ssmmessages:")]))
    ]]))
    error_message = "Resource * only for the dispatcher's sns:Publish (topics denied), X-Ray's two write actions and the tunnel's Session Manager channel (no resource-level permissions)."
  }
  assert {
    condition     = toset(flatten([for st in jsondecode(local.task_policies["tunnel"]).Statement : st.Action])) == toset(["ssmmessages:CreateControlChannel", "ssmmessages:CreateDataChannel", "ssmmessages:OpenControlChannel", "ssmmessages:OpenDataChannel"])
    error_message = "The tunnel task may open the ECS Exec channel and nothing else: no KMS, no secrets, no queues."
  }
  assert {
    condition     = !contains(keys(local.execution_policies), "tunnel") && contains(keys(aws_iam_role.execution), "tunnel")
    error_message = "The tunnel's execution role pulls the image and ships logs; it injects no secrets."
  }
  assert {
    condition     = !contains(keys(aws_iam_role.task), "operator") && !contains(keys(aws_iam_role.execution), "operator")
    error_message = "No operator task roles: cmd/operator runs from a person's terminal (ADR-011)."
  }
  assert {
    condition = alltrue([for s, p in local.task_policies : (
      strcontains(p, "\"xray:PutTraceSegments\"") && strcontains(p, "\"logs:PutLogEvents\"")
    ) == contains(["api", "dispatcher", "scheduler"], s)])
    error_message = "Only the services with a telemetry sidecar may write metrics and traces."
  }
  assert {
    condition = alltrue(flatten([for s, p in local.task_policies : [
      for st in jsondecode(p).Statement : st.Resource == [
        "arn:aws:logs:ap-south-1:123456789012:log-group:/notifex/notifex-test/metrics",
        "arn:aws:logs:ap-south-1:123456789012:log-group:/notifex/notifex-test/metrics:log-stream:*",
      ] if anytrue([for a in st.Action : startswith(a, "logs:")])
    ]]))
    error_message = "Tasks write logs only to the metrics log group (container logs go through the execution role's awslogs driver)."
  }
  assert {
    condition = alltrue(flatten([for s, p in local.task_policies : [
      for st in jsondecode(p).Statement : contains(st.Resource, var.tenant_data_key_arn) && st.Action != ["kms:DescribeKey"] ? can(st.Condition.StringEquals["kms:EncryptionContext:purpose"]) : true
    ]]))
    error_message = "Every tenant-data key grant except DescribeKey is conditioned on the purpose."
  }
  assert {
    condition = alltrue([for s, p in local.task_policies : (
      strcontains(p, "\"ses:SendEmail\"") || strcontains(p, "\"sns:Publish\"") || strcontains(p, "\"sts:AssumeRole\"")
    ) == (s == "dispatcher")])
    error_message = "Only the dispatcher sends email or SMS or assumes tenant roles."
  }
  assert {
    condition     = strcontains(local.task_policies["dispatcher"], "\"Effect\":\"Deny\"") && strcontains(local.task_policies["dispatcher"], "arn:aws:sns:*:*:*")
    error_message = "The dispatcher may not publish to topics."
  }
  assert {
    condition     = strcontains(local.task_policies["dispatcher"], "sts:ExternalId")
    error_message = "Tenant roles are assumed only with an external id."
  }
  assert {
    condition = alltrue([for s, p in local.task_policies : (
      length([for st in jsondecode(p).Statement : st if contains(st.Action, "sqs:ReceiveMessage")]) > 0
    ) == (s == "dispatcher")])
    error_message = "Only the dispatcher consumes queues."
  }
  assert {
    condition     = !contains(keys(local.task_policies), "migrate")
    error_message = "The migrate task role has no AWS permissions."
  }
  assert {
    condition = alltrue([for s, p in local.task_policies : (
      strcontains(p, "\"kms:GenerateDataKey\"],\"Condition\":{\"StringEquals\":{\"kms:EncryptionContext:purpose\":\"tenant-dek\"") == (s == "api")
    )])
    error_message = "Only the API creates tenant DEKs."
  }
  assert {
    condition = alltrue([for s, p in local.task_policies : (
      strcontains(p, "\"kms:EncryptionContext:purpose\":\"operator-totp\"") == (s == "api")
    )])
    error_message = "Operator TOTP: the API decrypts; no task creates them (people do, through modules/operator-access)."
  }
}

run "secrets_per_service" {
  command = apply
  assert {
    condition     = alltrue([for s, p in local.execution_policies : strcontains(p, var.db_master_secret_arn) == (s == "migrate")])
    error_message = "Only migrate reads the RDS master secret."
  }
  assert {
    condition     = alltrue([for s, p in local.execution_policies : strcontains(p, "arn:secret:scheduler-login") == contains(["scheduler", "migrate"], s)])
    error_message = "Only the scheduler (and migrate, which sets it) reads the scheduler login."
  }
  assert {
    condition     = !strcontains(local.execution_policies["scheduler"], "arn:secret:app-login") && !strcontains(local.execution_policies["scheduler"], "arn:secret:system-login")
    error_message = "The scheduler uses the owner login only."
  }
  assert {
    condition     = alltrue([for s, p in local.execution_policies : strcontains(p, "arn:secret:pepper") == (s == "api")])
    error_message = "Only the API reads the API key pepper."
  }
  assert {
    condition     = alltrue([for s, p in local.execution_policies : strcontains(p, "arn:secret:google") == (s == "api")])
    error_message = "Only the API reads OAuth secrets."
  }
  assert {
    condition     = alltrue([for s, p in local.execution_policies : strcontains(p, "kms:ViaService")])
    error_message = "Secret decryption only through Secrets Manager."
  }
  assert {
    condition     = alltrue([for r in aws_iam_role.task : strcontains(r.assume_role_policy, "aws:SourceAccount")])
    error_message = "Task roles trust ECS in this account only."
  }
}

run "web_and_egress_have_no_credentials" {
  command = apply
  assert {
    condition     = !contains(keys(aws_iam_role.task), "web") && !contains(keys(aws_iam_role.task), "egress")
    error_message = "The console and the egress proxy get no task role: no AWS credentials in those tasks."
  }
  assert {
    condition     = contains(keys(aws_iam_role.execution), "web") && contains(keys(aws_iam_role.execution), "egress") && !contains(keys(local.execution_policies), "egress") && !contains(keys(local.execution_policies), "web")
    error_message = "They pull images and ship logs, and read no secrets."
  }
}
