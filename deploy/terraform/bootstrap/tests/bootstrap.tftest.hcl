# Who can assume the CI roles (threat model R19, ADR-019 slice 7). Mocked
# provider: nothing reaches AWS.

mock_provider "aws" {
  mock_resource "aws_iam_openid_connect_provider" {
    defaults = { arn = "arn:aws:iam::123456789012:oidc-provider/token.actions.githubusercontent.com" }
  }
  mock_resource "aws_s3_bucket" {
    defaults = { arn = "arn:aws:s3:::notifex-prod-tfstate-123456789012" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:ap-south-1:123456789012:key/mock" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/mock" }
  }
  mock_resource "aws_ce_anomaly_monitor" {
    defaults = { arn = "arn:aws:ce::123456789012:anomalymonitor/mock" }
  }
}

variables {
  account_id         = "123456789012"
  env                = "prod"
  github_repository  = "example/notifex"
  monthly_budget_usd = 100
  budget_emails      = ["ops@example.test"]
}

run "ci_role_trust" {
  command = apply

  assert {
    condition = jsondecode(aws_iam_role.apply.assume_role_policy).Statement[0].Condition == {
      StringEquals = {
        "token.actions.githubusercontent.com:aud" = "sts.amazonaws.com"
        "token.actions.githubusercontent.com:sub" = "repo:example/notifex:environment:prod"
      }
    }
    error_message = "The admin apply role is assumable only from the repository's GitHub environment of the same name (exact match, no wildcards)."
  }
  assert {
    condition     = length(jsondecode(aws_iam_role.apply.assume_role_policy).Statement) == 1 && jsondecode(aws_iam_role.apply.assume_role_policy).Statement[0].Action == "sts:AssumeRoleWithWebIdentity"
    error_message = "One web-identity statement, nothing else."
  }
  assert {
    condition     = aws_iam_role.apply.max_session_duration == 3600
    error_message = "Apply sessions last at most an hour."
  }
  assert {
    condition = jsondecode(aws_iam_role.plan.assume_role_policy).Statement[0].Condition == {
      StringEquals = { "token.actions.githubusercontent.com:aud" = "sts.amazonaws.com" }
      StringLike = { "token.actions.githubusercontent.com:sub" = [
        "repo:example/notifex:pull_request",
        "repo:example/notifex:ref:refs/heads/main",
      ] }
    }
    error_message = "The read-only plan role: pull requests and main of this repository only."
  }
  assert {
    condition     = aws_iam_role_policy_attachment.plan_read.policy_arn == "arn:aws:iam::aws:policy/ReadOnlyAccess"
    error_message = "Plan is read-only."
  }
}

run "staging_role_names_its_own_environment" {
  command = apply
  variables { env = "staging" }
  assert {
    condition     = jsondecode(aws_iam_role.apply.assume_role_policy).Statement[0].Condition.StringEquals["token.actions.githubusercontent.com:sub"] == "repo:example/notifex:environment:staging"
    error_message = "Each account's apply role trusts only its own environment."
  }
}
