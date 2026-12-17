variable "name" {
  description = "Resource name prefix, e.g. notifex-staging."
  type        = string
}

variable "domain" {
  description = "Base domain; the console, REST and gRPC hosts are app., api. and grpc. under it."
  type        = string
}

variable "route53_zone_id" {
  description = "Hosted zone for the domain (certificate validation and aliases)."
  type        = string
  validation {
    condition     = length(var.route53_zone_id) > 0
    error_message = "The edge needs a Route 53 zone: its certificates are DNS-validated."
  }
}

variable "vpc_id" {
  description = "VPC id."
  type        = string
}

variable "private_subnet_ids" {
  description = "Subnets for the internal ALB."
  type        = list(string)
}

variable "api_rate_per_5min" {
  description = "Per-IP request ceiling on the api and grpc hosts in 5 minutes (a coarse edge cap; per-key limits are in the app)."
  type        = number
  default     = 60000
}

variable "console_auth_rate_per_5min" {
  description = "Per-IP ceiling on console sign-in, sign-up and password-reset posts in 5 minutes."
  type        = number
  default     = 100
}

variable "waf_log_retention_days" {
  description = "Retention of WAF logs (blocked and counted requests only), days (at most 7)."
  type        = number
  default     = 7
  validation {
    condition     = contains([1, 3, 5, 7], var.waf_log_retention_days)
    error_message = "Logs are kept at most 7 days (owner decision, ADR-019): one of 1, 3, 5, 7."
  }
}
