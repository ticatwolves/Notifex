# The staging environment (its own AWS account, docs/10 §2). Plan and apply run
# from CI through the OIDC roles in bootstrap/; nothing is applied in 8a.

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
  # Bucket and region come from backend.hcl (see bootstrap/ outputs):
  #   terraform init -backend-config=backend.hcl
  backend "s3" {
    key          = "envs/staging/terraform.tfstate"
    encrypt      = true
    use_lockfile = true
  }
}

provider "aws" {
  region              = "ap-south-1" # ADR-008: the only region
  allowed_account_ids = [var.account_id]
  default_tags {
    tags = {
      Project     = "notifex"
      Environment = "staging"
      ManagedBy   = "terraform"
    }
  }
}

# CloudFront's certificate and WAF exist only in us-east-1 (ADR-008
# amendment): configuration, plus logs of blocked and counted requests.
provider "aws" {
  alias               = "us_east_1"
  region              = "us-east-1"
  allowed_account_ids = [var.account_id]
  default_tags {
    tags = {
      Project     = "notifex"
      Environment = "staging"
      ManagedBy   = "terraform"
    }
  }
}

module "foundation" {
  source                      = "../../modules/foundation"
  providers                   = { aws = aws, aws.us_east_1 = aws.us_east_1 }
  env                         = "staging"
  stage                       = var.stage
  email_domain                = var.email_domain
  route53_zone_id             = var.route53_zone_id
  sms_monthly_spend_limit_usd = var.sms_monthly_spend_limit_usd
  secret_versions             = var.secret_versions
  domain                      = var.domain
  domain_zone_id              = var.domain_zone_id
  core_image                  = var.core_image
  web_image                   = var.web_image
  otel_image                  = var.otel_image
  slo                         = var.slo
}
