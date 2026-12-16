variable "name" {
  description = "Instance identifier, e.g. notifex-staging."
  type        = string
}

variable "vpc_id" {
  description = "VPC id."
  type        = string
}

variable "subnet_ids" {
  description = "Isolated database subnets, one per AZ."
  type        = list(string)
}

variable "client_security_group_ids" {
  description = "Security groups allowed to reach Postgres, by name. Slice 6 adds the services' groups."
  type        = map(string)
  default     = {}
}

variable "engine_major" {
  description = "PostgreSQL major version."
  type        = string
  default     = "17"
}

variable "instance_class" {
  description = "Instance class (stage default in foundation)."
  type        = string
}

variable "multi_az" {
  description = "Multi-AZ standby (ADR-008: on before production launch)."
  type        = bool
}

variable "allocated_storage_gb" {
  description = "Initial gp3 storage."
  type        = number
  default     = 50
}

variable "max_allocated_storage_gb" {
  description = "Storage autoscaling ceiling."
  type        = number
  default     = 500
}

variable "backup_retention_days" {
  description = "Automated backup and PITR window (docs/10 §5: 7-14)."
  type        = number
  default     = 14
  validation {
    condition     = var.backup_retention_days >= 7 && var.backup_retention_days <= 35
    error_message = "backup_retention_days must be 7-35."
  }
}

variable "deletion_protection" {
  description = "Refuse deletes."
  type        = bool
  default     = true
}

variable "rds_kms_key_arn" {
  description = "CMK for storage and Performance Insights."
  type        = string
}

variable "secrets_kms_key_arn" {
  description = "CMK for the RDS-managed master secret."
  type        = string
}
