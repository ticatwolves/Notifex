variable "name" {
  description = "Environment prefix, e.g. notifex-staging."
  type        = string
}

variable "kms_key_arn" {
  description = "CMK for the alert topics (secrets-kms \"alerts\": CloudWatch may use it)."
  type        = string
}

variable "metrics_namespace" {
  description = "CloudWatch namespace the telemetry sidecars write to, e.g. Notifex/staging."
  type        = string
}

variable "alb_arn_suffix" {
  description = "ALB ARN suffix."
  type        = string
}

variable "api_target_groups" {
  description = "ARN suffixes of the api's target groups by fixed name (rest, grpc): the accept SLOs are measured on them. Static keys: the suffixes are known only after apply."
  type        = map(string)
}

variable "db_instance_id" {
  description = "RDS instance identifier."
  type        = string
}

variable "cluster_name" {
  description = "ECS cluster name."
  type        = string
}

variable "slo" {
  description = "SLO thresholds (docs/07); starting points, tuned with the 8b load tests."
  type = object({
    accept_p99_seconds      = optional(number, 0.1)
    error_rate_percent      = optional(number, 1)
    availability_target     = optional(number, 99.9)
    outbox_lag_seconds      = optional(number, 5)
    partition_coverage_days = optional(number, 3)
    db_cpu_percent          = optional(number, 80)
    db_free_storage_gib     = optional(number, 5)
    db_max_connections      = optional(number, 150)
    ses_bounce_rate         = optional(number, 0.05)
    ses_complaint_rate      = optional(number, 0.001)
  })
  default = {}
}
