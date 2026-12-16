mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-south-1" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
}
mock_provider "random" {}

variables {
  name = "notifex-test"
}

run "generated_secrets_never_reach_state" {
  command = apply
  assert {
    condition     = alltrue([for v in aws_secretsmanager_secret_version.generated : v.secret_string == null || v.secret_string == ""])
    error_message = "Generated secrets are write-only: no value in state."
  }
  assert {
    condition     = alltrue([for v in aws_secretsmanager_secret_version.generated : v.secret_string_wo == null])
    error_message = "Write-only values are not persisted."
  }
  assert {
    condition     = alltrue([for v in aws_secretsmanager_secret_version.generated : v.secret_string_wo_version == 1])
    error_message = "Version 1 until rotated."
  }
  assert {
    condition     = length(aws_secretsmanager_secret_version.generated) == 5 && length(aws_secretsmanager_secret.manual) == 4
    error_message = "Three logins and two app keys generated; three OAuth secrets by hand."
  }
  assert {
    condition     = alltrue([for s in concat(values(aws_secretsmanager_secret.generated), values(aws_secretsmanager_secret.manual)) : s.kms_key_id == aws_kms_key.this["secrets"].arn])
    error_message = "Every secret uses the secrets CMK."
  }
  assert {
    condition     = alltrue([for k in aws_kms_key.this : k.enable_key_rotation])
    error_message = "Every CMK rotates."
  }
}

run "rotation_bumps_one_version" {
  command = apply
  variables { secret_versions = { "db/app-login" = 2 } }
  assert {
    condition     = aws_secretsmanager_secret_version.generated["db/app-login"].secret_string_wo_version == 2 && aws_secretsmanager_secret_version.generated["db/system-login"].secret_string_wo_version == 1
    error_message = "Only the bumped secret rotates."
  }
}

# The alert topics' key (ADR-019 slice 9): CloudWatch alarms may use it, from
# this account only; no other key grants CloudWatch anything.
run "alerts_key" {
  assert {
    condition = alltrue([for k, key in aws_kms_key.this : (
      strcontains(key.policy, "cloudwatch.amazonaws.com") == (k == "alerts")
    )])
    error_message = "Only the alerts key is usable by CloudWatch."
  }
  assert {
    condition     = one([for st in jsondecode(aws_kms_key.this["alerts"].policy).Statement : st.Condition.StringEquals["aws:SourceAccount"] if st.Sid == "CloudWatchAlarmsPublish"]) == "123456789012"
    error_message = "CloudWatch uses the alerts key only for this account's alarms."
  }
}
