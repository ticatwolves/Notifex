output "address" {
  description = "Endpoint host name."
  value       = aws_db_instance.this.address
}

output "port" {
  description = "Endpoint port."
  value       = aws_db_instance.this.port
}

output "security_group_id" {
  description = "The database security group."
  value       = aws_security_group.db.id
}

output "master_secret_arn" {
  description = "RDS-managed master secret (JSON username/password). The migrate task only."
  value       = aws_db_instance.this.master_user_secret[0].secret_arn
}

output "client_security_group_ids" {
  description = "Security groups admitted to Postgres, by name (for review and tests)."
  value       = var.client_security_group_ids
}

output "identifier" {
  description = "DB instance identifier (CloudWatch dimension)."
  value       = aws_db_instance.this.identifier
}
