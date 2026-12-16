output "configuration_set" {
  description = "SES configuration set (SES_CONFIGURATION_SET)."
  value       = aws_sesv2_configuration_set.this.configuration_set_name
}

output "email_identity_arn" {
  description = "SES domain identity ARN."
  value       = aws_sesv2_email_identity.domain.arn
}

output "configuration_set_arn" {
  description = "SES configuration set ARN."
  value       = aws_sesv2_configuration_set.this.arn
}
