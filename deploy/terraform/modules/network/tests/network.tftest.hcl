mock_provider "aws" {
  mock_data "aws_availability_zones" {
    defaults = { names = ["ap-south-1a", "ap-south-1b", "ap-south-1c"] }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-south-1" }
  }
  mock_data "aws_ami" {
    defaults = { id = "ami-0123456789abcdef0" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:ap-south-1:123456789012:log-group:/notifex/test/vpc-flow" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/notifex-test-vpc-flow" }
  }
}

variables {
  name             = "notifex-test"
  logs_kms_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/logs"
}

run "alpha_uses_fck_nat" {
  command = apply
  variables { nat_mode = "fck-nat" }
  assert {
    condition     = length(aws_instance.fck_nat) == 1 && length(aws_nat_gateway.this) == 0
    error_message = "fck-nat only."
  }
  assert {
    condition     = length(aws_route.private_fck_nat) == 2 && length(aws_route.private_nat_gateway) == 0
    error_message = "Both private route tables go through fck-nat."
  }
  assert {
    condition     = aws_instance.fck_nat[0].metadata_options[0].http_tokens == "required"
    error_message = "IMDSv2 only."
  }
}

run "beta_uses_one_nat_gateway" {
  command = apply
  variables { nat_mode = "gateway-single" }
  assert {
    condition     = length(aws_nat_gateway.this) == 1 && length(aws_route.private_nat_gateway) == 2 && length(aws_instance.fck_nat) == 0
    error_message = "One NAT gateway serving both AZs."
  }
}

run "prod_has_a_nat_gateway_per_az" {
  command = apply
  variables {
    nat_mode            = "gateway-per-az"
    interface_endpoints = ["sqs", "kms"]
  }
  assert {
    condition     = length(aws_nat_gateway.this) == 2
    error_message = "NAT per AZ."
  }
  assert {
    condition     = aws_route.private_nat_gateway[0].nat_gateway_id != aws_route.private_nat_gateway[1].nat_gateway_id
    error_message = "Each AZ routes through its own NAT gateway."
  }
  assert {
    condition     = length(aws_vpc_endpoint.interface) == 2 && alltrue([for e in aws_vpc_endpoint.interface : e.private_dns_enabled])
    error_message = "Interface endpoints follow the input."
  }
}

run "subnets_span_two_azs_and_nothing_is_public_by_default" {
  command = apply
  variables { nat_mode = "fck-nat" }
  assert {
    condition     = length(distinct([for s in aws_subnet.private : s.availability_zone])) == 2
    error_message = "Two AZs from day one."
  }
  assert {
    condition     = alltrue([for s in aws_subnet.public : !s.map_public_ip_on_launch])
    error_message = "No automatic public IPs."
  }
  assert {
    condition     = length(aws_route_table_association.database) == 2
    error_message = "Database subnets use the route table with no route out."
  }
  assert {
    condition     = length(aws_default_security_group.this.ingress) == 0 && length(aws_default_security_group.this.egress) == 0
    error_message = "The default security group allows nothing."
  }
}

run "bad_nat_mode_is_refused" {
  command = plan
  variables { nat_mode = "nat-instance" }
  expect_failures = [var.nat_mode]
}

run "egress_subnets_are_fenced" {
  command = apply
  variables { nat_mode = "gateway-per-az" }
  assert {
    condition     = length(aws_subnet.egress) == 2 && length(distinct([for s in aws_subnet.egress : s.availability_zone])) == 2
    error_message = "Egress proxy subnets in both AZs."
  }
  assert {
    condition     = alltrue([for i, a in aws_route_table_association.egress : a.route_table_id == aws_route_table.private[i].id])
    error_message = "Egress subnets go out through their AZ's NAT."
  }
  assert {
    condition = alltrue([for c in concat(aws_subnet.database[*].cidr_block, aws_subnet.public[*].cidr_block) :
      anytrue([for r in aws_network_acl_rule.egress_out : r.cidr_block == c && r.rule_action == "deny" && r.protocol == "-1" && r.rule_number < 120])
    ])
    error_message = "The proxy can never reach the database or public subnets."
  }
  assert {
    condition = alltrue([for r in aws_network_acl_rule.egress_out : r.rule_action == "deny" || r.rule_number > 190 || (
      contains(aws_subnet.private[*].cidr_block, r.cidr_block) && r.protocol == "6" && (r.from_port == 443 || r.from_port >= 1024)
    )])
    error_message = "Inside the VPC the proxy may reach only HTTPS endpoints and replies in the app subnets; everything else is denied by rule 190."
  }
  assert {
    condition     = one([for r in aws_network_acl_rule.egress_out : r if r.rule_number == 190]).rule_action == "deny" && one([for r in aws_network_acl_rule.egress_out : r if r.rule_number == 190]).cidr_block == var.cidr
    error_message = "Rule 190 denies the rest of the VPC before the internet rules."
  }
  assert {
    condition     = alltrue([for r in aws_network_acl_rule.egress_out : r.rule_number < 200 || (r.cidr_block == "0.0.0.0/0" && r.rule_action == "allow" && (contains([443, 25, 465, 587], r.from_port) && r.to_port == r.from_port || r.from_port == 1024 && r.to_port == 65535))])
    error_message = "To the internet only the proxy's allowed ports."
  }
  assert {
    condition     = alltrue([for r in aws_network_acl_rule.egress_in : (r.from_port == 3128 && contains(aws_subnet.private[*].cidr_block, r.cidr_block)) || (r.from_port == 1024 && r.to_port == 65535)])
    error_message = "In: the dispatcher's subnets on 3128 and replies only."
  }
}

# Logs are kept at most 7 days (owner decision, ADR-019).
run "flow_logs_kept_at_most_7_days" {
  variables { nat_mode = "gateway-single" }
  assert {
    condition     = aws_cloudwatch_log_group.flow.retention_in_days == 7
    error_message = "Flow logs are kept 7 days."
  }
}

run "longer_retention_is_refused" {
  command = plan
  variables {
    nat_mode           = "gateway-single"
    log_retention_days = 14
  }
  expect_failures = [var.log_retention_days]
}
