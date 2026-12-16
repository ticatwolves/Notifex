variable "account_id" {
  description = "This environment's AWS account; the provider refuses any other."
  type        = string
}

variable "stage" {
  description = "alpha, beta, prod or ga (docs/10 §13)."
  type        = string
}

variable "email_domain" {
  description = "Platform sending domain."
  type        = string
}

variable "route53_zone_id" {
  description = "Hosted zone for the sending domain; empty to publish DNS by hand."
  type        = string
  default     = ""
}

variable "sms_monthly_spend_limit_usd" {
  description = "SNS SMS monthly spend limit."
  type        = number
  default     = 1
}

variable "secret_versions" {
  description = "Bump a generated secret's version to rotate it."
  type        = map(number)
  default     = {}
}

variable "domain" {
  description = "Base domain for app., api. and grpc."
  type        = string
}

variable "domain_zone_id" {
  description = "Hosted zone for domain (edge certificates and aliases)."
  type        = string
}

variable "core_image" {
  description = "Go core image pinned by digest; CI sets it (slice 7)."
  type        = string
}

variable "web_image" {
  description = "Console image pinned by digest; CI sets it (slice 7)."
  type        = string
}

variable "otel_image" {
  description = "ADOT collector for the telemetry sidecars (v0.51.0), pinned by digest; bump deliberately."
  type        = string
  default     = "public.ecr.aws/aws-observability/aws-otel-collector@sha256:955e240b27d7fd3c7995fd937db4b963975948eb553f656d8c37a564e5b5e07d"
}

variable "slo" {
  description = "SLO alarm thresholds (modules/alarms); omit for docs/07's starting points, tune after the 8b load tests."
  type        = any
  default     = {}
}
