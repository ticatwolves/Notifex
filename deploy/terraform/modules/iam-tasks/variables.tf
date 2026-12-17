variable "name" {
  description = "Name prefix, e.g. notifex-staging."
  type        = string
}

variable "account_id" {
  description = "AWS account id."
  type        = string
}

variable "region" {
  description = "AWS region."
  type        = string
}

variable "dispatch_queue_arns" {
  description = "Dispatch queue ARNs by channel."
  type        = map(string)
}

variable "receipts_queue_arn" {
  description = "SES receipts queue ARN."
  type        = string
}

variable "sqs_kms_key_arn" {
  description = "Queue CMK."
  type        = string
}

variable "tenant_data_key_arn" {
  description = "Tenant-data CMK (per-tenant DEKs, operator TOTP)."
  type        = string
}

variable "secrets_kms_key_arn" {
  description = "Secrets Manager CMK."
  type        = string
}

variable "secret_arns" {
  description = "Secret ARNs by name, from secrets-kms."
  type        = map(string)
}

variable "db_master_secret_arn" {
  description = "RDS-managed master secret; the migrate task only."
  type        = string
}

variable "ses_identity_arn_pattern" {
  description = "SES identities the dispatcher may send from (the platform domain and tenant custom domains)."
  type        = string
}

variable "ses_configuration_set_arn" {
  description = "SES configuration set ARN."
  type        = string
}
