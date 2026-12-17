# Platform messaging (ADR-005, docs/10 §7): the SES sending domain with
# DKIM, a configuration set whose events reach the receipts queue through
# SNS (ADR-015), and SNS SMS settings with spend alarms.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

# ---- SES

resource "aws_sesv2_email_identity" "domain" {
  email_identity         = var.email_domain
  configuration_set_name = aws_sesv2_configuration_set.this.configuration_set_name
  dkim_signing_attributes {
    next_signing_key_length = "RSA_2048_BIT"
  }
}

resource "aws_sesv2_email_identity_mail_from_attributes" "domain" {
  email_identity         = aws_sesv2_email_identity.domain.email_identity
  mail_from_domain       = "bounce.${var.email_domain}"
  behavior_on_mx_failure = "REJECT_MESSAGE"
}

resource "aws_sesv2_configuration_set" "this" {
  configuration_set_name = var.name
  delivery_options {
    tls_policy = "REQUIRE"
  }
  reputation_options {
    reputation_metrics_enabled = true
  }
  sending_options {
    sending_enabled = true
  }
  suppression_options {
    suppressed_reasons = ["BOUNCE", "COMPLAINT"]
  }
}

resource "aws_sns_topic" "ses_events" {
  name              = "${var.name}-ses-events"
  kms_master_key_id = var.sqs_kms_key_arn
}

resource "aws_sns_topic_policy" "ses_events" {
  arn = aws_sns_topic.ses_events.arn
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "SESPublishes"
      Effect    = "Allow"
      Principal = { Service = "ses.amazonaws.com" }
      Action    = "sns:Publish"
      Resource  = aws_sns_topic.ses_events.arn
      Condition = {
        StringEquals = { "aws:SourceAccount" = var.account_id }
        StringLike   = { "aws:SourceArn" = "arn:aws:ses:*:${var.account_id}:configuration-set/${var.name}" }
      }
    }]
  })
}

resource "aws_sesv2_configuration_set_event_destination" "receipts" {
  configuration_set_name = aws_sesv2_configuration_set.this.configuration_set_name
  event_destination_name = "receipts"
  event_destination {
    enabled              = true
    matching_event_types = ["SEND", "DELIVERY", "BOUNCE", "COMPLAINT", "REJECT", "DELIVERY_DELAY", "RENDERING_FAILURE"]
    sns_destination {
      topic_arn = aws_sns_topic.ses_events.arn
    }
  }
}

resource "aws_sns_topic_subscription" "receipts" {
  topic_arn            = aws_sns_topic.ses_events.arn
  protocol             = "sqs"
  endpoint             = var.receipts_queue_arn
  raw_message_delivery = false # the consumer parses the SNS envelope (ADR-015)
}

resource "aws_sqs_queue_policy" "receipts" {
  queue_url = var.receipts_queue_url
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid       = "SESEventsTopicDelivers"
        Effect    = "Allow"
        Principal = { Service = "sns.amazonaws.com" }
        Action    = "sqs:SendMessage"
        Resource  = var.receipts_queue_arn
        Condition = { ArnEquals = { "aws:SourceArn" = aws_sns_topic.ses_events.arn } }
      },
      {
        Sid       = "DenyInsecureTransport"
        Effect    = "Deny"
        Principal = "*"
        Action    = "sqs:*"
        Resource  = var.receipts_queue_arn
        Condition = { Bool = { "aws:SecureTransport" = "false" } }
      },
    ]
  })
}

# DNS, when the zone is managed here.
resource "aws_route53_record" "dkim" {
  count   = var.route53_zone_id == "" ? 0 : 3
  zone_id = var.route53_zone_id
  name    = "${aws_sesv2_email_identity.domain.dkim_signing_attributes[0].tokens[count.index]}._domainkey.${var.email_domain}"
  type    = "CNAME"
  ttl     = 1800
  records = ["${aws_sesv2_email_identity.domain.dkim_signing_attributes[0].tokens[count.index]}.dkim.amazonses.com"]
}

resource "aws_route53_record" "dmarc" {
  count   = var.route53_zone_id == "" ? 0 : 1
  zone_id = var.route53_zone_id
  name    = "_dmarc.${var.email_domain}"
  type    = "TXT"
  ttl     = 1800
  records = ["v=DMARC1; p=quarantine; adkim=s; aspf=r"]
}

resource "aws_route53_record" "mail_from_mx" {
  count   = var.route53_zone_id == "" ? 0 : 1
  zone_id = var.route53_zone_id
  name    = "bounce.${var.email_domain}"
  type    = "MX"
  ttl     = 1800
  records = ["10 feedback-smtp.${var.region}.amazonses.com"]
}

resource "aws_route53_record" "mail_from_spf" {
  count   = var.route53_zone_id == "" ? 0 : 1
  zone_id = var.route53_zone_id
  name    = "bounce.${var.email_domain}"
  type    = "TXT"
  ttl     = 1800
  records = ["v=spf1 include:amazonses.com -all"]
}

# ---- SNS SMS (account-level settings; one account per environment)

resource "aws_cloudwatch_log_group" "sms_delivery" {
  # SNS names these groups itself; created here for retention and the key.
  name              = "sns/${var.region}/${var.account_id}/DirectPublishToPhoneNumber"
  retention_in_days = 7 # logs kept at most 7 days (ADR-019)
  kms_key_id        = var.logs_kms_key_arn
}

resource "aws_cloudwatch_log_group" "sms_delivery_failure" {
  name              = "sns/${var.region}/${var.account_id}/DirectPublishToPhoneNumber/Failure"
  retention_in_days = 7 # logs kept at most 7 days (ADR-019)
  kms_key_id        = var.logs_kms_key_arn
}

resource "aws_iam_role" "sms_delivery_logs" {
  name = "${var.name}-sns-sms-delivery-logs"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "sns.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = { StringEquals = { "aws:SourceAccount" = var.account_id } }
    }]
  })
}

resource "aws_iam_role_policy" "sms_delivery_logs" {
  role = aws_iam_role.sms_delivery_logs.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:PutLogEvents", "logs:DescribeLogStreams"]
      Resource = ["${aws_cloudwatch_log_group.sms_delivery.arn}:*", "${aws_cloudwatch_log_group.sms_delivery_failure.arn}:*"]
    }]
  })
}

resource "aws_sns_sms_preferences" "this" {
  default_sms_type                      = "Transactional"
  monthly_spend_limit                   = var.sms_monthly_spend_limit_usd
  delivery_status_iam_role_arn          = aws_iam_role.sms_delivery_logs.arn
  delivery_status_success_sampling_rate = "10" # every failure, 10% of successes (docs/10 §7)
}

# Alarms at 70% and 90% of the monthly limit; the platform daily cap
# (PLATFORM_SMS_DAILY_CAP) sits below it so the limit is never hit.
resource "aws_cloudwatch_metric_alarm" "sms_spend" {
  for_each            = toset(["70", "90"])
  alarm_name          = "${var.name}-sms-spend-${each.key}pct"
  alarm_description   = "SNS SMS month-to-date spend at ${each.key}% of the limit. Runbook: docs/runbooks/sms-spend.md"
  namespace           = "AWS/SNS"
  metric_name         = "SMSMonthToDateSpentUSD"
  statistic           = "Maximum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.sms_monthly_spend_limit_usd * tonumber(each.key) / 100
  treat_missing_data  = "notBreaching"
  # 70%: a ticket to plan (raise the limit or tighten tenant caps); 90%: a
  # page, because SNS stops sending at the limit.
  alarm_actions = each.key == "90" ? var.page_topic_arns : var.ticket_topic_arns
  ok_actions    = each.key == "90" ? var.page_topic_arns : var.ticket_topic_arns
}
