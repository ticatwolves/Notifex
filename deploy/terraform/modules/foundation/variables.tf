variable "env" {
  description = "Environment as the services see it (NOTIFEX_ENV)."
  type        = string
  validation {
    condition     = contains(["dev", "staging", "prod"], var.env)
    error_message = "env must be dev, staging or prod."
  }
}

variable "stage" {
  description = "Maturity stage (docs/10 §13): alpha, beta, prod or ga. Drives Multi-AZ, NAT, endpoints and minimum tasks."
  type        = string
  validation {
    condition     = contains(["alpha", "beta", "prod", "ga"], var.stage)
    error_message = "stage must be alpha, beta, prod or ga."
  }
}

variable "vpc_cidr" {
  description = "VPC /16."
  type        = string
  default     = "10.40.0.0/16"
}

variable "db_instance_class" {
  description = "Override the stage's RDS instance class."
  type        = string
  default     = null
}

variable "deletion_protection" {
  description = "RDS deletion protection."
  type        = bool
  default     = true
}

variable "email_domain" {
  description = "Platform sending domain (SES)."
  type        = string
}

variable "route53_zone_id" {
  description = "Hosted zone for the sending domain; empty to publish DNS records by hand."
  type        = string
  default     = ""
}

variable "sms_monthly_spend_limit_usd" {
  description = "SNS SMS monthly spend limit (USD); keep it at or below the AWS quota."
  type        = number
  default     = 1
}

variable "secret_versions" {
  description = "Version per generated secret; bump one to rotate it (docs/runbooks/rotate-secrets.md)."
  type        = map(number)
  default     = {}
}

variable "domain" {
  description = "Base domain for the console (app.), REST (api.) and gRPC (grpc.) hosts."
  type        = string
}

variable "domain_zone_id" {
  description = "Hosted zone for domain: the edge's certificates are DNS-validated there and its aliases live there."
  type        = string
}

variable "core_image" {
  description = "Go core image pinned by digest (from CI, slice 7)."
  type        = string
}

variable "web_image" {
  description = "Console image pinned by digest (from CI, slice 7)."
  type        = string
}

variable "otel_image" {
  description = "ADOT collector image for the telemetry sidecars, pinned by digest."
  type        = string
}

variable "slo" {
  description = "SLO alarm thresholds (modules/alarms); defaults are docs/07's starting points."
  type        = any
  default     = {}
}
