output "key_arns" {
  description = "CMK ARNs by purpose: rds, sqs, logs, secrets, ecr, tenant-data, alerts."
  value       = { for k, v in aws_kms_key.this : k => v.arn }
}

output "tenant_data_alias" {
  description = "Alias the services use for NOTIFEX_KMS_KEY_ID."
  value       = aws_kms_alias.this["tenant-data"].name
}

output "secret_arns" {
  description = "Secret ARNs by name (generated and manual)."
  value = merge(
    { for k, v in aws_secretsmanager_secret.generated : k => v.arn },
    { for k, v in aws_secretsmanager_secret.manual : k => v.arn },
  )
}
