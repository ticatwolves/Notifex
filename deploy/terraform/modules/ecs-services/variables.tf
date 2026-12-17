variable "name" {
  description = "Resource name prefix, e.g. notifex-staging."
  type        = string
}

variable "region" {
  description = "AWS region."
  type        = string
}

variable "vpc_id" {
  description = "VPC id."
  type        = string
}

variable "private_subnet_ids" {
  description = "Task subnets (every service but the egress proxy)."
  type        = list(string)
}

variable "private_subnet_cidrs" {
  description = "Task subnet CIDRs; the internal ALB lives here too (TRUSTED_PROXIES)."
  type        = list(string)
}

variable "egress_subnet_ids" {
  description = "The egress proxy's subnets."
  type        = list(string)
}

variable "core_image" {
  description = "Go core image, pinned by digest (repo@sha256:...)."
  type        = string
  validation {
    condition     = can(regex("@sha256:[0-9a-f]{64}$", var.core_image))
    error_message = "Pin the core image by digest; tags are mutable."
  }
}

variable "web_image" {
  description = "Console image, pinned by digest."
  type        = string
  validation {
    condition     = can(regex("@sha256:[0-9a-f]{64}$", var.web_image))
    error_message = "Pin the web image by digest; tags are mutable."
  }
}

variable "task_role_arns" {
  description = "Task role ARNs by service (none for web and egress)."
  type        = map(string)
}

variable "execution_role_arns" {
  description = "Execution role ARNs by service."
  type        = map(string)
}

variable "service_env" {
  description = "Plain environment by service, plus \"common\" for every Go service."
  type        = map(map(string))
}

variable "service_secrets" {
  description = "Secrets Manager references by service (env name => ARN[:key::])."
  type        = map(map(string))
}

variable "min_tasks" {
  description = "Minimum tasks per long-running service (the stage's value)."
  type        = number
}

variable "max_tasks" {
  description = "Autoscaling ceiling per service."
  type        = map(number)
  default     = { api = 10, web = 4, dispatcher = 20, egress = 6 }
}

variable "scheduler_tasks" {
  description = "Scheduler tasks; one holds the lease (ADR-014 §7)."
  type        = number
}

variable "dispatcher_spot_weight" {
  description = "FARGATE_SPOT weight for the dispatcher above its on-demand base (0 disables Spot)."
  type        = number
  default     = 3
}

variable "alb_security_group_id" {
  description = "The internal ALB's security group (from the edge module)."
  type        = string
}

variable "alb_arn_suffix" {
  description = "ALB ARN suffix, for request-count scaling."
  type        = string
}

variable "target_groups" {
  description = "Target groups: api_rest, api_grpc, web (arn and arn_suffix)."
  type        = map(object({ arn = string, arn_suffix = string }))
}

variable "db_security_group_id" {
  description = "RDS security group, for egress rules."
  type        = string
}

variable "dispatch_queue_names" {
  description = "Dispatch queue names, for age-based dispatcher scaling."
  type        = list(string)
}

variable "logs_kms_key_arn" {
  description = "CMK for the log groups."
  type        = string
}

variable "log_retention_days" {
  description = "CloudWatch log retention for the services, days (at most 7)."
  type        = number
  default     = 7
  validation {
    condition     = contains([1, 3, 5, 7], var.log_retention_days)
    error_message = "Logs are kept at most 7 days (owner decision, ADR-019): one of 1, 3, 5, 7."
  }
}

variable "console_origin" {
  description = "Console origin, e.g. https://app.example.com."
  type        = string
}

variable "api_origin" {
  description = "Public API origin, e.g. https://api.example.com."
  type        = string
}

variable "otel_image" {
  description = "ADOT collector image for the telemetry sidecar, pinned by digest (public.ecr.aws/aws-observability/aws-otel-collector@sha256:...)."
  type        = string
  validation {
    condition     = can(regex("@sha256:[0-9a-f]{64}$", var.otel_image))
    error_message = "otel_image must be pinned by digest (@sha256:...)."
  }
}

variable "metrics_namespace" {
  description = "CloudWatch namespace for the services' metrics, e.g. Notifex/staging."
  type        = string
}

variable "tunnel_image" {
  description = "Image for the database tunnel task: Amazon Linux 2023 minimal (it needs only sleep), pinned by digest; bump deliberately."
  type        = string
  default     = "public.ecr.aws/amazonlinux/amazonlinux:2023-minimal@sha256:25794959aab7b0b78fc72e6d4efc8231edb514e90b776be67dd693d2f7ecbd84"
  validation {
    condition     = can(regex("@sha256:[0-9a-f]{64}$", var.tunnel_image))
    error_message = "tunnel_image must be pinned by digest (@sha256:...)."
  }
}

variable "tunnel_lifetime_seconds" {
  description = "The database tunnel task stops itself after this long, even if nobody stops it."
  type        = number
  default     = 3600
  validation {
    condition     = var.tunnel_lifetime_seconds >= 300 && var.tunnel_lifetime_seconds <= 14400
    error_message = "Between 5 minutes and 4 hours."
  }
}
