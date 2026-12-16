# Offline: mocked AWS provider; nothing is called.
mock_provider "aws" {
  mock_resource "aws_db_instance" {
    defaults = {
      master_user_secret = [{ secret_arn = "arn:aws:secretsmanager:ap-south-1:123456789012:secret:rds-master", kms_key_id = "k", secret_status = "active" }]
    }
  }
}

variables {
  name                = "notifex-test"
  vpc_id              = "vpc-1"
  subnet_ids          = ["subnet-a", "subnet-b"]
  instance_class      = "db.t4g.small"
  multi_az            = false
  rds_kms_key_arn     = "arn:aws:kms:ap-south-1:123456789012:key/rds"
  secrets_kms_key_arn = "arn:aws:kms:ap-south-1:123456789012:key/secrets"
}

run "never_public_and_encrypted" {
  command = apply
  assert {
    condition     = aws_db_instance.this.publicly_accessible == false
    error_message = "RDS must never be publicly accessible."
  }
  assert {
    condition     = aws_db_instance.this.storage_encrypted && aws_db_instance.this.kms_key_id == var.rds_kms_key_arn
    error_message = "Storage must be encrypted with the RDS CMK."
  }
  assert {
    condition     = aws_db_instance.this.manage_master_user_password && aws_db_instance.this.password == null
    error_message = "The master password is managed by RDS, never set in Terraform."
  }
  assert {
    condition     = aws_db_instance.this.deletion_protection && !aws_db_instance.this.skip_final_snapshot
    error_message = "Deletion protection and a final snapshot are required."
  }
  assert {
    condition     = aws_db_instance.this.backup_retention_period >= 7
    error_message = "Backups and PITR for at least 7 days."
  }
  assert {
    condition     = one([for p in aws_db_parameter_group.this.parameter : p.value if p.name == "rds.force_ssl"]) == "1"
    error_message = "TLS must be forced."
  }
  assert {
    condition     = one([for p in aws_db_parameter_group.this.parameter : p.value if p.name == "log_statement"]) == "none"
    error_message = "Statement logging would capture role DDL."
  }
  assert {
    condition     = length(aws_vpc_security_group_ingress_rule.clients) == 0
    error_message = "No ingress until services are named (slice 6)."
  }
}

run "multi_az_follows_the_input" {
  command = apply
  variables { multi_az = true }
  assert {
    condition     = aws_db_instance.this.multi_az
    error_message = "multi_az must follow the stage."
  }
}

run "short_backups_are_refused" {
  command = plan
  variables { backup_retention_days = 3 }
  expect_failures = [var.backup_retention_days]
}
