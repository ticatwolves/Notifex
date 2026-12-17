output "vpc_id" {
  description = "VPC id."
  value       = aws_vpc.this.id
}

output "vpc_cidr" {
  description = "VPC CIDR."
  value       = aws_vpc.this.cidr_block
}

output "public_subnet_ids" {
  description = "Public subnets (ALB, NAT)."
  value       = aws_subnet.public[*].id
}

output "private_subnet_ids" {
  description = "Private subnets (tasks)."
  value       = aws_subnet.private[*].id
}

output "private_subnet_cidrs" {
  description = "Private subnet CIDRs."
  value       = aws_subnet.private[*].cidr_block
}

output "database_subnet_ids" {
  description = "Isolated database subnets (no route out)."
  value       = aws_subnet.database[*].id
}

output "egress_ips" {
  description = "Fixed egress IPs, published for tenant webhook allowlists."
  value       = concat(aws_eip.nat[*].public_ip, aws_eip.fck_nat[*].public_ip)
}

output "egress_subnet_ids" {
  description = "The egress proxy's subnets (ADR-019 slice 6)."
  value       = aws_subnet.egress[*].id
}

output "egress_subnet_cidrs" {
  description = "Egress proxy subnet CIDRs."
  value       = aws_subnet.egress[*].cidr_block
}

output "egress_nacl_rules" {
  description = "The egress subnets' network ACL rules (for review and tests)."
  value       = { out = local.egress_nacl_out, in = local.egress_nacl_in }
}
