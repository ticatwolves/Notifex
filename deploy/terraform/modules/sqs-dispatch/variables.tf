variable "env" {
  description = "Environment name as the services see it (NOTIFEX_ENV): staging or prod."
  type        = string
}

variable "channels" {
  description = "Dispatch channels."
  type        = list(string)
  default     = ["email", "sms", "push", "slack", "outlook", "webhook", "whatsapp"]
}

variable "kms_key_arn" {
  description = "CMK for SSE-KMS."
  type        = string
}

variable "age_alarm_seconds" {
  description = "Alarm when the oldest message is older than this for 5 minutes."
  type        = number
  default     = 30
}

variable "alarm_topic_arns" {
  description = "SNS topics notified by alarms (slice 6 adds the alert topic)."
  type        = list(string)
  default     = []
}
