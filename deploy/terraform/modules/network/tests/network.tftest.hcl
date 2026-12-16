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
