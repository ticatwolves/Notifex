# Offline: mocked providers; nothing is called.
mock_provider "aws" {
  mock_resource "aws_acm_certificate" {
    defaults = {
      arn = "arn:aws:acm:ap-south-1:123456789012:certificate/mock"
      domain_validation_options = [
        { domain_name = "app.staging.example.test", resource_record_name = "_a.app.staging.example.test.", resource_record_type = "CNAME", resource_record_value = "_x.acm-validations.aws." },
        { domain_name = "api.staging.example.test", resource_record_name = "_a.api.staging.example.test.", resource_record_type = "CNAME", resource_record_value = "_y.acm-validations.aws." },
        { domain_name = "grpc.staging.example.test", resource_record_name = "_a.grpc.staging.example.test.", resource_record_type = "CNAME", resource_record_value = "_z.acm-validations.aws." },
      ]
    }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_elb_service_account" {
    defaults = { arn = "arn:aws:iam::718504428378:root" }
  }
  mock_data "aws_security_group" {
    defaults = { id = "sg-cloudfront-vpc-origin" }
  }
  mock_resource "aws_lb" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:loadbalancer/app/notifex-staging/abc", dns_name = "internal-notifex.ap-south-1.elb.amazonaws.com" }
  }
  mock_resource "aws_lb_target_group" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:targetgroup/mock/1" }
  }
  mock_resource "aws_acm_certificate_validation" {
    defaults = { certificate_arn = "arn:aws:acm:ap-south-1:123456789012:certificate/mock" }
  }
  mock_resource "aws_lb_listener" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:listener/app/notifex-staging/abc/def" }
  }
  mock_resource "aws_cloudfront_function" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:function/notifex-staging-client-ip" }
  }
  mock_resource "aws_s3_bucket" {
    defaults = { arn = "arn:aws:s3:::notifex-staging-alb-logs-x" }
  }
}

mock_provider "aws" {
  alias = "us_east_1"
  mock_resource "aws_acm_certificate" {
    defaults = { arn = "arn:aws:acm:us-east-1:123456789012:certificate/mock" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_resource "aws_acm_certificate_validation" {
    defaults = { certificate_arn = "arn:aws:acm:us-east-1:123456789012:certificate/mock" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/notifex-staging/mock" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:us-east-1:123456789012:log-group:aws-waf-logs-notifex-staging" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:us-east-1:123456789012:key/mock" }
  }
}

variables {
  name               = "notifex-staging"
  domain             = "staging.example.test"
  route53_zone_id    = "Z123"
  vpc_id             = "vpc-1"
  private_subnet_ids = ["subnet-p1", "subnet-p2"]
}

run "alb_is_unreachable_except_through_cloudfront" {
  command = apply
  assert {
    condition     = aws_lb.this.internal && aws_lb.this.subnets == toset(var.private_subnet_ids)
    error_message = "The ALB is internal, in the private subnets."
  }
  assert {
    condition     = aws_vpc_security_group_ingress_rule.alb_from_cloudfront.referenced_security_group_id == "sg-cloudfront-vpc-origin" && aws_vpc_security_group_ingress_rule.alb_from_cloudfront.from_port == 443
    error_message = "Only CloudFront's VPC origin group reaches the ALB, on 443."
  }
  assert {
    condition     = aws_lb.this.drop_invalid_header_fields && aws_lb.this.desync_mitigation_mode == "strictest" && aws_lb.this.access_logs[0].enabled
    error_message = "Invalid headers dropped, strictest desync mitigation, access logs on."
  }
  assert {
    condition     = aws_lb_listener.https.protocol == "HTTPS" && startswith(aws_lb_listener.https.ssl_policy, "ELBSecurityPolicy-TLS13") && aws_lb_listener.https.default_action[0].type == "fixed-response"
    error_message = "HTTPS only, a TLS 1.3 policy, and unknown hosts get a 404."
  }
  assert {
    condition     = aws_lb_target_group.this["api_grpc"].protocol_version == "GRPC" && aws_lb_target_group.this["api_grpc"].port == 9090
    error_message = "gRPC has its own HTTP/2 target group."
  }
  assert {
    condition     = toset(flatten([for r in aws_lb_listener_rule.host : [for c in r.condition : c.host_header[0].values]])) == toset(["app.staging.example.test", "api.staging.example.test", "grpc.staging.example.test"])
    error_message = "Routing is by host: app., api. and grpc."
  }
  assert {
    condition     = aws_cloudfront_vpc_origin.alb.vpc_origin_endpoint_config[0].origin_protocol_policy == "https-only"
    error_message = "CloudFront reaches the ALB over HTTPS only."
  }
}

run "cloudfront" {
  command = apply
  assert {
    condition     = aws_cloudfront_distribution.this.web_acl_id == aws_wafv2_web_acl.this.arn
    error_message = "WAF is attached to the distribution."
  }
  assert {
    condition     = aws_cloudfront_distribution.this.aliases == toset(["app.staging.example.test", "api.staging.example.test", "grpc.staging.example.test"])
    error_message = "All three hosts go through CloudFront."
  }
  assert {
    condition     = aws_cloudfront_distribution.this.viewer_certificate[0].minimum_protocol_version == "TLSv1.2_2021" && aws_cloudfront_distribution.this.viewer_certificate[0].ssl_support_method == "sni-only"
    error_message = "TLS 1.2+ at the edge."
  }
  assert {
    condition     = aws_cloudfront_distribution.this.default_cache_behavior[0].grpc_config[0].enabled && aws_cloudfront_distribution.this.default_cache_behavior[0].viewer_protocol_policy != "allow-all"
    error_message = "gRPC on; no plain HTTP."
  }
  assert {
    condition     = one(aws_cloudfront_distribution.this.default_cache_behavior[0].function_association).event_type == "viewer-request" && one(aws_cloudfront_distribution.this.default_cache_behavior[0].function_association).function_arn == aws_cloudfront_function.client_ip.arn
    error_message = "The client-IP function runs on every dynamic request."
  }
  assert {
    condition     = aws_cloudfront_function.client_ip.code == file("${path.module}/client-ip.js") && aws_cloudfront_function.client_ip.publish
    error_message = "The published function is client-ip.js (behaviour tested in tests/client-ip.test.mjs)."
  }
  assert {
    condition     = length(aws_cloudfront_distribution.this.ordered_cache_behavior) == 1 && one(aws_cloudfront_distribution.this.ordered_cache_behavior).path_pattern == "/_next/static/*"
    error_message = "Only content-hashed console assets are cached."
  }
  assert {
    condition     = aws_cloudfront_response_headers_policy.security.security_headers_config[0].strict_transport_security[0].access_control_max_age_sec >= 31536000
    error_message = "HSTS for at least a year."
  }
}

run "waf" {
  command = apply
  assert {
    condition     = aws_wafv2_web_acl.this.scope == "CLOUDFRONT"
    error_message = "CloudFront-scope WAF."
  }
  assert {
    condition     = toset([for r in aws_wafv2_web_acl.this.rule : r.name]) == toset(["ip-reputation", "known-bad-inputs", "common", "console-auth-rate", "api-rate"])
    error_message = "Managed rule groups plus the two rate rules."
  }
  assert {
    condition     = one([for r in aws_wafv2_web_acl.this.rule : r if r.name == "console-auth-rate"]).statement[0].rate_based_statement[0].limit == 100
    error_message = "Console auth posts are limited per IP (threat model R1)."
  }
  assert {
    condition     = one(one(one([for r in aws_wafv2_web_acl.this.rule : r if r.name == "common"]).statement[0].managed_rule_group_statement).rule_action_override).name == "SizeRestrictions_BODY"
    error_message = "Only the body-size rule is relaxed (to count)."
  }
  assert {
    condition     = alltrue([for r in aws_wafv2_web_acl.this.rule : !r.visibility_config[0].sampled_requests_enabled]) && !aws_wafv2_web_acl.this.visibility_config[0].sampled_requests_enabled
    error_message = "No sampled requests: request detail stays out of us-east-1."
  }
  assert {
    condition     = aws_wafv2_web_acl_logging_configuration.this.logging_filter[0].default_behavior == "DROP"
    error_message = "Only blocked and counted requests are logged."
  }
  assert {
    condition     = length(aws_wafv2_web_acl_logging_configuration.this.redacted_fields) == 3
    error_message = "Authorization, cookies and query strings are redacted."
  }
  assert {
    condition     = aws_cloudwatch_log_group.waf.kms_key_id == aws_kms_key.waf_logs.arn && aws_cloudwatch_log_group.waf.retention_in_days == 7
    error_message = "WAF logs are encrypted and kept 7 days."
  }
}

run "zone_is_required" {
  command = plan
  variables { route53_zone_id = "" }
  expect_failures = [var.route53_zone_id]
}

# Logs are kept at most 7 days (owner decision, ADR-019), the ALB access
# logs included: 6 days current plus 1 as a noncurrent version.
run "logs_kept_at_most_7_days" {
  assert {
    condition     = aws_cloudwatch_log_group.waf.retention_in_days <= 7
    error_message = "WAF logs are kept at most 7 days."
  }
  assert {
    condition = one([for r in aws_s3_bucket_lifecycle_configuration.alb_logs.rule : (
      one(r.expiration).days + one(r.noncurrent_version_expiration).noncurrent_days
    )]) <= 7
    error_message = "ALB access logs are kept at most 7 days."
  }
}

run "longer_waf_retention_is_refused" {
  command = plan
  variables { waf_log_retention_days = 30 }
  expect_failures = [var.waf_log_retention_days]
}
