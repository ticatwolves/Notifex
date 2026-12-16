variable "name" {
  description = "Name prefix, e.g. notifex-staging."
  type        = string
}

variable "secret_versions" {
  description = "Version per generated secret; bump one to rotate it. Keys: db/app-login, db/system-login, db/scheduler-login, app/api-key-pepper, app/recipient-hash-key."
  type        = map(number)
  default     = {}
}

variable "secret_recovery_days" {
  description = "Days a deleted secret can be restored."
  type        = number
  default     = 30
}
