output "alb_security_group_id" {
  description = "The internal ALB's security group."
  value       = aws_security_group.alb.id
}

output "alb_arn_suffix" {
  description = "ALB ARN suffix (CloudWatch dimension)."
  value       = aws_lb.this.arn_suffix
}

output "target_groups" {
  description = "Target groups by name: arn and arn_suffix."
  value       = { for k, tg in aws_lb_target_group.this : k => { arn = tg.arn, arn_suffix = tg.arn_suffix } }
}

output "hosts" {
  description = "Public hostnames."
  value       = local.hosts
}

output "distribution_id" {
  description = "CloudFront distribution id."
  value       = aws_cloudfront_distribution.this.id
}
