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
