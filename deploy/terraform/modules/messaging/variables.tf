variable "name" {
  description = "Name prefix, e.g. notifex-staging; also the SES configuration set (SES_CONFIGURATION_SET)."
  type        = string
}

variable "account_id" {
  description = "AWS account id (for source conditions)."
  type        = string
}

variable "region" {
  description = "AWS region."
  type        = string
}

variable "email_domain" {
  description = "Platform sending domain, verified in SES."
  type        = string
}

variable "route53_zone_id" {
  description = "Hosted zone for the sending domain; empty to publish DNS records by hand."
  type        = string
  default     = ""
}

variable "receipts_queue_arn" {
  description = "SES receipts queue ARN."
  type        = string
}

variable "receipts_queue_url" {
  description = "SES receipts queue URL."
  type        = string
}

variable "sqs_kms_key_arn" {
  description = "CMK for the SES events topic (shared with the queues)."
  type        = string
}

variable "logs_kms_key_arn" {
  description = "CMK for CloudWatch Logs."
  type        = string
}

variable "sms_monthly_spend_limit_usd" {
  description = "Account SMS spend limit; must not exceed the AWS-granted quota."
  type        = number
  default     = 1
}

variable "page_topic_arns" {
  description = "Topics for alarms that need someone now (SMS spend at 90%)."
  type        = list(string)
  default     = []
}

variable "ticket_topic_arns" {
  description = "Topics for next-working-day alarms (SMS spend at 70%)."
  type        = list(string)
  default     = []
}
