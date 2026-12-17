# The role people assume for the database tunnel (ADR-011 amendment,
# 2026-12-17). Offline: mocked AWS provider; the assertions read the policy
# documents.
mock_provider "aws" {}

variables {
  name                = "notifex-staging"
  account_id          = "123456789012"
  region              = "ap-south-1"
  cluster_name        = "notifex-staging"
  cluster_arn         = "arn:aws:ecs:ap-south-1:123456789012:cluster/notifex-staging"
  tunnel_family       = "notifex-staging-tunnel"
  tunnel_role_arns    = ["arn:aws:iam::123456789012:role/notifex-staging-tunnel-task", "arn:aws:iam::123456789012:role/notifex-staging-tunnel-execution"]
  db_instance_arn     = "arn:aws:rds:ap-south-1:123456789012:db:notifex-staging"
  login_secret_arns   = ["arn:secret:app-login", "arn:secret:system-login"]
  secrets_kms_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/secrets"
  tenant_data_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/tenant"
}

run "access" {
  command = apply

  assert {
    condition     = jsondecode(output.trust_policy).Statement[0].Condition.Bool["aws:MultiFactorAuthPresent"] == "true" && jsondecode(output.trust_policy).Statement[0].Principal.AWS == "arn:aws:iam::123456789012:root"
    error_message = "Only people in this account, with MFA, can assume the role."
  }
  assert {
    condition     = aws_iam_role.this.max_session_duration == 3600
    error_message = "Sessions last at most an hour, like the tunnel."
  }
  assert {
    condition = alltrue(flatten([for st in jsondecode(output.policy).Statement : [
      for a in st.Action : !strcontains(a, "*")
    ]]))
    error_message = "No wildcard actions."
  }
  assert {
    condition     = alltrue([for st in jsondecode(output.policy).Statement : st.Resource != ["*"]])
    error_message = "Every grant names its resources."
  }
  assert {
    condition = toset(flatten([for st in jsondecode(output.policy).Statement : st.Action])) == toset([
      "ecs:RunTask", "iam:PassRole", "ecs:DescribeTasks", "ecs:StopTask", "ecs:ExecuteCommand",
      "ssm:StartSession", "ssm:TerminateSession", "ssm:ResumeSession", "rds:DescribeDBInstances",
      "secretsmanager:GetSecretValue", "kms:Decrypt", "kms:DescribeKey", "kms:GenerateDataKey",
    ])
    error_message = "Exactly the actions the tunnel, cmd/operator and psql need."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      st.Resource == ["arn:aws:ecs:ap-south-1:123456789012:task-definition/notifex-staging-tunnel:*"] && st.Condition.ArnEquals["ecs:cluster"] == var.cluster_arn
    if contains(st.Action, "ecs:RunTask")])
    error_message = "RunTask only for the tunnel's task definition, only in this cluster."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      st.Condition.StringEquals["ecs:container-name"] == "tunnel"
    if contains(st.Action, "ecs:ExecuteCommand")])
    error_message = "ECS Exec only into the tunnel container, never into a service."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      alltrue([for r in st.Resource : !startswith(r, "arn:aws:ssm:") || r == "arn:aws:ssm:ap-south-1::document/AWS-StartPortForwardingSessionToRemoteHost"])
    if contains(st.Action, "ssm:StartSession")])
    error_message = "Session Manager only with the port-forwarding document: no shell."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      toset(st.Resource) == toset(var.tunnel_role_arns) && st.Condition.StringEquals["iam:PassedToService"] == "ecs-tasks.amazonaws.com"
    if contains(st.Action, "iam:PassRole")])
    error_message = "PassRole only for the tunnel's two roles, only to ECS tasks."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      st.Resource == ["arn:secret:app-login", "arn:secret:system-login"]
    if contains(st.Action, "secretsmanager:GetSecretValue")])
    error_message = "Only the app and system logins: not the RDS master secret, not the scheduler login, not app keys."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      st.Condition.StringEquals["kms:EncryptionContext:purpose"] == "operator-totp"
    if contains(st.Action, "kms:GenerateDataKey")])
    error_message = "The tenant-data key only to seal operator TOTP secrets: never a tenant DEK."
  }
  assert {
    condition = alltrue([for st in jsondecode(output.policy).Statement :
      st.Resource == [var.secrets_kms_key_arn] && st.Condition.StringEquals["kms:ViaService"] == "secretsmanager.ap-south-1.amazonaws.com"
    if contains(st.Action, "kms:Decrypt")])
    error_message = "Decrypt only the secrets key, only through Secrets Manager: never tenant data."
  }
}
