# VPC across two AZs (a third is reserved in the CIDR plan), three subnet
# tiers, egress by fck-nat or NAT gateways, and VPC endpoints (docs/10 §4).

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

data "aws_availability_zones" "available" {
  state = "available"
}

data "aws_region" "current" {}

locals {
  azs = slice(data.aws_availability_zones.available.names, 0, 2)
  # /16 split into /20s: index 0-2 public, 4-6 private, 8-10 database,
  # 12-14 egress proxy; the third of each is reserved for a third AZ.
  public_cidrs   = [for i in range(2) : cidrsubnet(var.cidr, 4, i)]
  private_cidrs  = [for i in range(2) : cidrsubnet(var.cidr, 4, 4 + i)]
  database_cidrs = [for i in range(2) : cidrsubnet(var.cidr, 4, 8 + i)]
  egress_cidrs   = [for i in range(2) : cidrsubnet(var.cidr, 4, 12 + i)]
  nat_gateways   = var.nat_mode == "gateway-per-az" ? 2 : (var.nat_mode == "gateway-single" ? 1 : 0)
}

resource "aws_vpc" "this" {
  cidr_block           = var.cidr
  enable_dns_support   = true
  enable_dns_hostnames = true
  tags                 = { Name = var.name }
}

# No rules: the default security group allows nothing.
resource "aws_default_security_group" "this" {
  vpc_id = aws_vpc.this.id
}

resource "aws_internet_gateway" "this" {
  vpc_id = aws_vpc.this.id
  tags   = { Name = var.name }
}

resource "aws_subnet" "public" {
  count                   = 2
  vpc_id                  = aws_vpc.this.id
  cidr_block              = local.public_cidrs[count.index]
  availability_zone       = local.azs[count.index]
  map_public_ip_on_launch = false
  tags                    = { Name = "${var.name}-public-${local.azs[count.index]}", Tier = "public" }
}

resource "aws_subnet" "private" {
  count             = 2
  vpc_id            = aws_vpc.this.id
  cidr_block        = local.private_cidrs[count.index]
  availability_zone = local.azs[count.index]
  tags              = { Name = "${var.name}-private-${local.azs[count.index]}", Tier = "private" }
}

resource "aws_subnet" "database" {
  count             = 2
  vpc_id            = aws_vpc.this.id
  cidr_block        = local.database_cidrs[count.index]
  availability_zone = local.azs[count.index]
  tags              = { Name = "${var.name}-database-${local.azs[count.index]}", Tier = "database" }
}

# The egress proxy's own subnets (ADR-019 slice 6, threat model R3). They
# share the private route tables (out through NAT), and a network ACL keeps
# the proxy off everything inside the VPC but the endpoints and its replies.
resource "aws_subnet" "egress" {
  count             = 2
  vpc_id            = aws_vpc.this.id
  cidr_block        = local.egress_cidrs[count.index]
  availability_zone = local.azs[count.index]
  tags              = { Name = "${var.name}-egress-${local.azs[count.index]}", Tier = "egress" }
}

resource "aws_route_table_association" "egress" {
  count          = 2
  subnet_id      = aws_subnet.egress[count.index].id
  route_table_id = aws_route_table.private[count.index].id
}

locals {
  # Ports the proxy may reach on the internet: egress.AllowedPort.
  egress_internet_ports = [[443, 443], [25, 25], [465, 465], [587, 587], [1024, 65535]]
  # Network ACLs are stateless and evaluated in rule order; first match wins.
  egress_nacl_out = concat(
    # Nothing to the database or public subnets (NAT is a route, not a
    # destination: internet traffic still matches the rules below).
    [for i, c in concat(local.database_cidrs, local.public_cidrs) : { rule = 100 + i, action = "deny", cidr = c, from = 0, to = 0, proto = "-1" }],
    # Into the app subnets only HTTPS (interface endpoints) and replies to
    # the dispatcher's ephemeral ports; security groups there admit only
    # the groups they name, which the proxy's isn't.
    [for i, c in local.private_cidrs : { rule = 120 + i, action = "allow", cidr = c, from = 443, to = 443, proto = "6" }],
    [for i, c in local.private_cidrs : { rule = 130 + i, action = "allow", cidr = c, from = 1024, to = 65535, proto = "6" }],
    [{ rule = 190, action = "deny", cidr = var.cidr, from = 0, to = 0, proto = "-1" }],
    [for i, p in local.egress_internet_ports : { rule = 200 + i, action = "allow", cidr = "0.0.0.0/0", from = p[0], to = p[1], proto = "6" }],
  )
  egress_nacl_in = concat(
    [for i, c in local.private_cidrs : { rule = 100 + i, action = "allow", cidr = c, from = 3128, to = 3128, proto = "6" }],
    # Replies from the internet and the endpoints.
    [{ rule = 200, action = "allow", cidr = "0.0.0.0/0", from = 1024, to = 65535, proto = "6" }],
  )
}

resource "aws_network_acl" "egress" {
  vpc_id     = aws_vpc.this.id
  subnet_ids = aws_subnet.egress[*].id
  tags       = { Name = "${var.name}-egress" }
}

resource "aws_network_acl_rule" "egress_out" {
  for_each       = { for r in local.egress_nacl_out : tostring(r.rule) => r }
  network_acl_id = aws_network_acl.egress.id
  egress         = true
  rule_number    = each.value.rule
  rule_action    = each.value.action
  protocol       = each.value.proto
  cidr_block     = each.value.cidr
  from_port      = each.value.from
  to_port        = each.value.to
}

resource "aws_network_acl_rule" "egress_in" {
  for_each       = { for r in local.egress_nacl_in : tostring(r.rule) => r }
  network_acl_id = aws_network_acl.egress.id
  egress         = false
  rule_number    = each.value.rule
  rule_action    = each.value.action
  protocol       = each.value.proto
  cidr_block     = each.value.cidr
  from_port      = each.value.from
  to_port        = each.value.to
}

resource "aws_route_table" "public" {
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${var.name}-public" }
}

resource "aws_route" "public_internet" {
  route_table_id         = aws_route_table.public.id
  destination_cidr_block = "0.0.0.0/0"
  gateway_id             = aws_internet_gateway.this.id
}

resource "aws_route_table_association" "public" {
  count          = 2
  subnet_id      = aws_subnet.public[count.index].id
  route_table_id = aws_route_table.public.id
}

# One private route table per AZ, so NAT per AZ keeps traffic in its AZ.
resource "aws_route_table" "private" {
  count  = 2
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${var.name}-private-${local.azs[count.index]}" }
}

resource "aws_route_table_association" "private" {
  count          = 2
  subnet_id      = aws_subnet.private[count.index].id
  route_table_id = aws_route_table.private[count.index].id
}

# Database subnets have no route out at all.
resource "aws_route_table" "database" {
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${var.name}-database" }
}

resource "aws_route_table_association" "database" {
  count          = 2
  subnet_id      = aws_subnet.database[count.index].id
  route_table_id = aws_route_table.database.id
}

# ---- NAT gateways (beta onward)

resource "aws_eip" "nat" {
  count  = local.nat_gateways
  domain = "vpc"
  tags   = { Name = "${var.name}-nat-${count.index}" }
}

resource "aws_nat_gateway" "this" {
  count         = local.nat_gateways
  allocation_id = aws_eip.nat[count.index].id
  subnet_id     = aws_subnet.public[count.index].id
  tags          = { Name = "${var.name}-nat-${count.index}" }
  depends_on    = [aws_internet_gateway.this]
}

resource "aws_route" "private_nat_gateway" {
  count                  = local.nat_gateways > 0 ? 2 : 0
  route_table_id         = aws_route_table.private[count.index].id
  destination_cidr_block = "0.0.0.0/0"
  nat_gateway_id         = aws_nat_gateway.this[min(count.index, local.nat_gateways - 1)].id
}

# ---- fck-nat (alpha): one instance with a fixed Elastic IP. A single point
# of failure, acceptable for alpha only (docs/10 §4).

data "aws_ami" "fck_nat" {
  count       = var.nat_mode == "fck-nat" ? 1 : 0
  most_recent = true
  owners      = ["568608671756"] # fck-nat's publisher
  filter {
    name   = "name"
    values = ["fck-nat-al2023-*-arm64-ebs"]
  }
}

resource "aws_security_group" "fck_nat" {
  count       = var.nat_mode == "fck-nat" ? 1 : 0
  name        = "${var.name}-fck-nat"
  description = "fck-nat: forwards private subnet traffic out"
  vpc_id      = aws_vpc.this.id
}

resource "aws_vpc_security_group_ingress_rule" "fck_nat" {
  count             = var.nat_mode == "fck-nat" ? 4 : 0
  security_group_id = aws_security_group.fck_nat[0].id
  description       = "private and egress subnet ${count.index}"
  cidr_ipv4         = concat(local.private_cidrs, local.egress_cidrs)[count.index]
  ip_protocol       = "-1"
}

resource "aws_vpc_security_group_egress_rule" "fck_nat" {
  count             = var.nat_mode == "fck-nat" ? 1 : 0
  security_group_id = aws_security_group.fck_nat[0].id
  description       = "internet"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

resource "aws_network_interface" "fck_nat" {
  count             = var.nat_mode == "fck-nat" ? 1 : 0
  subnet_id         = aws_subnet.public[0].id
  security_groups   = [aws_security_group.fck_nat[0].id]
  source_dest_check = false
  tags              = { Name = "${var.name}-fck-nat" }
}

resource "aws_eip" "fck_nat" {
  count             = var.nat_mode == "fck-nat" ? 1 : 0
  domain            = "vpc"
  network_interface = aws_network_interface.fck_nat[0].id
  tags              = { Name = "${var.name}-fck-nat" }
}

resource "aws_instance" "fck_nat" {
  count         = var.nat_mode == "fck-nat" ? 1 : 0
  ami           = data.aws_ami.fck_nat[0].id
  instance_type = var.fck_nat_instance_type
  monitoring    = true
  primary_network_interface {
    network_interface_id = aws_network_interface.fck_nat[0].id
  }
  metadata_options {
    http_tokens = "required"
  }
  root_block_device {
    encrypted = true
  }
  tags = { Name = "${var.name}-fck-nat" }
}

resource "aws_route" "private_fck_nat" {
  count                  = var.nat_mode == "fck-nat" ? 2 : 0
  route_table_id         = aws_route_table.private[count.index].id
  destination_cidr_block = "0.0.0.0/0"
  network_interface_id   = aws_network_interface.fck_nat[0].id
}

# ---- Endpoints

# Free; S3 traffic (ECR layers, buckets) skips NAT.
resource "aws_vpc_endpoint" "s3" {
  vpc_id            = aws_vpc.this.id
  service_name      = "com.amazonaws.${data.aws_region.current.region}.s3"
  vpc_endpoint_type = "Gateway"
  route_table_ids   = aws_route_table.private[*].id
}

resource "aws_security_group" "endpoints" {
  count       = length(var.interface_endpoints) > 0 ? 1 : 0
  name        = "${var.name}-endpoints"
  description = "Interface VPC endpoints: HTTPS from the VPC"
  vpc_id      = aws_vpc.this.id
}

resource "aws_vpc_security_group_ingress_rule" "endpoints" {
  count             = length(var.interface_endpoints) > 0 ? 1 : 0
  security_group_id = aws_security_group.endpoints[0].id
  description       = "HTTPS from the VPC"
  cidr_ipv4         = var.cidr
  from_port         = 443
  to_port           = 443
  ip_protocol       = "tcp"
}

resource "aws_vpc_endpoint" "interface" {
  for_each            = toset(var.interface_endpoints)
  vpc_id              = aws_vpc.this.id
  service_name        = "com.amazonaws.${data.aws_region.current.region}.${each.key}"
  vpc_endpoint_type   = "Interface"
  subnet_ids          = aws_subnet.private[*].id
  security_group_ids  = [aws_security_group.endpoints[0].id]
  private_dns_enabled = true
  tags                = { Name = "${var.name}-${each.key}" }
}

# ---- Flow logs (rejected traffic, for security investigations)

resource "aws_cloudwatch_log_group" "flow" {
  name              = "/notifex/${var.name}/vpc-flow"
  retention_in_days = var.log_retention_days
  kms_key_id        = var.logs_kms_key_arn
}

resource "aws_iam_role" "flow" {
  name = "${var.name}-vpc-flow"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "vpc-flow-logs.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "flow" {
  role = aws_iam_role.flow.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:PutLogEvents", "logs:DescribeLogStreams"]
      Resource = "${aws_cloudwatch_log_group.flow.arn}:*"
    }]
  })
}

resource "aws_flow_log" "this" {
  vpc_id          = aws_vpc.this.id
  traffic_type    = "REJECT"
  log_destination = aws_cloudwatch_log_group.flow.arn
  iam_role_arn    = aws_iam_role.flow.arn
}
