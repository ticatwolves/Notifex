variable "name" {
  description = "Name prefix, e.g. notifex-staging."
  type        = string
}

variable "cidr" {
  description = "VPC CIDR; a /16 is split into /20s per tier and AZ."
  type        = string
  default     = "10.40.0.0/16"
  validation {
    condition     = can(cidrnetmask(var.cidr)) && endswith(var.cidr, "/16")
    error_message = "cidr must be a /16."
  }
}

variable "nat_mode" {
  description = "fck-nat (alpha), gateway-single (beta) or gateway-per-az (prod onward)."
  type        = string
  validation {
    condition     = contains(["fck-nat", "gateway-single", "gateway-per-az"], var.nat_mode)
    error_message = "nat_mode must be fck-nat, gateway-single or gateway-per-az."
  }
}

variable "fck_nat_instance_type" {
  description = "Instance type for fck-nat (ARM)."
  type        = string
  default     = "t4g.nano"
}

variable "interface_endpoints" {
  description = "Interface endpoint service names (sqs, sns, email-smtp, ecr.api, ecr.dkr, logs, kms, secretsmanager)."
  type        = list(string)
  default     = []
}

variable "logs_kms_key_arn" {
  description = "CMK for CloudWatch Logs."
  type        = string
}

variable "log_retention_days" {
  description = "Flow log retention."
  type        = number
  default     = 90
}
