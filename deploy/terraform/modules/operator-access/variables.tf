variable "name" {
  description = "Resource name prefix, e.g. notifex-staging."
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

variable "cluster_name" {
  description = "ECS cluster the tunnel runs in."
  type        = string
}

variable "cluster_arn" {
  description = "ECS cluster ARN."
  type        = string
}

variable "tunnel_family" {
  description = "Task definition family of the database tunnel."
  type        = string
}

variable "tunnel_role_arns" {
  description = "The tunnel's task and execution roles (passed to ECS by RunTask)."
  type        = list(string)
}

variable "db_instance_arn" {
  description = "RDS instance ARN."
  type        = string
}

variable "login_secret_arns" {
  description = "Secrets of the app and system database logins."
  type        = list(string)
}

variable "secrets_kms_key_arn" {
  description = "CMK that encrypts the secrets."
  type        = string
}

variable "tenant_data_key_arn" {
  description = "Tenant-data CMK (operator TOTP secrets are sealed under it with purpose operator-totp)."
  type        = string
}
