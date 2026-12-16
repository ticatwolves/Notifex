variable "account_id" {
  description = "The account being bootstrapped; the provider refuses any other."
  type        = string
}

variable "env" {
  description = "staging or prod (one account each)."
  type        = string
  validation {
    condition     = contains(["staging", "prod"], var.env)
    error_message = "env must be staging or prod."
  }
}

variable "github_repository" {
  description = "owner/name of the repository whose workflows may assume the CI roles."
  type        = string
  validation {
    condition     = can(regex("^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", var.github_repository))
    error_message = "github_repository must be owner/name."
  }
}

variable "monthly_budget_usd" {
  description = "Monthly cost budget."
  type        = number
}

variable "anomaly_threshold_usd" {
  description = "Alert on a daily cost anomaly at least this large."
  type        = number
  default     = 20
}

variable "budget_emails" {
  description = "Who gets budget and anomaly alerts."
  type        = list(string)
}
