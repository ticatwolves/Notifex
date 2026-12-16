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
  description = "Ticket when the oldest message is older than this for 5 minutes (the dispatch-lag SLO)."
  type        = number
  default     = 30
}

variable "age_page_seconds" {
  description = "Page when the oldest message is older than this for 5 minutes."
  type        = number
  default     = 300
}

variable "page_topic_arns" {
  description = "Topics for alarms that need someone now (DLQ, severe queue age)."
  type        = list(string)
  default     = []
}

variable "ticket_topic_arns" {
  description = "Topics for next-working-day alarms (queue age above the SLO)."
  type        = list(string)
  default     = []
}
