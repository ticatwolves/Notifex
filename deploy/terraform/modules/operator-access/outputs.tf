output "role_arn" {
  description = "Role to assume (with MFA) for the tunnel, cmd/operator and psql."
  value       = aws_iam_role.this.arn
}

output "policy" {
  description = "The role's policy document (for review and tests)."
  value       = jsonencode({ Version = "2012-10-17", Statement = local.statements })
}

output "trust_policy" {
  description = "The role's trust policy (for review and tests)."
  value       = aws_iam_role.this.assume_role_policy
}
