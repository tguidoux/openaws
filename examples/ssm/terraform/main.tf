terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = ">= 5.0"
    }
  }
}

variable "access_key" {
  description = "openaws access key ID (the local config.yaml seeds AKIAIOSFODNN7EXAMPLE)"
  type        = string
  default     = "AKIAIOSFODNN7EXAMPLE"
}

variable "secret_key" {
  description = "openaws secret access key"
  type        = string
  default     = "dev-only-not-for-production"
  sensitive   = true
}

provider "aws" {
  region     = "us-east-1"
  access_key = var.access_key
  secret_key = var.secret_key

  # openaws has no EC2 metadata service and no STS account lookup by default.
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true

  endpoints {
    ssm = "http://localhost:9330"
    kms = "http://localhost:9330"
  }
}

resource "aws_ssm_parameter" "db_host" {
  name        = "/myapp/prod/db/host"
  description = "Database host"
  type        = "String"
  value       = "db.internal"
  tags = {
    app = "myapp"
  }
}

resource "aws_ssm_parameter" "db_password" {
  name  = "/myapp/prod/db/password"
  type  = "SecureString"
  value = "s3cr3t" # encrypted with the OpenSSM local KMS key (alias/aws/ssm)
}

resource "aws_ssm_parameter" "zones" {
  name  = "/myapp/prod/zones"
  type  = "StringList"
  value = "a,b,c"
}

data "aws_ssm_parameter" "db_host" {
  name       = aws_ssm_parameter.db_host.name
  depends_on = [aws_ssm_parameter.db_host]
}

output "db_host" {
  value = nonsensitive(data.aws_ssm_parameter.db_host.value)
}
