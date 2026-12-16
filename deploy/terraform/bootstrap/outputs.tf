output "state_bucket" {
  description = "For envs/<env>/backend.hcl."
  value       = aws_s3_bucket.state.bucket
}

output "plan_role_arn" {
  description = "CI plan role (pull requests, main)."
  value       = aws_iam_role.plan.arn
}

output "apply_role_arn" {
  description = "CI apply role (the protected GitHub environment only)."
  value       = aws_iam_role.apply.arn
}
