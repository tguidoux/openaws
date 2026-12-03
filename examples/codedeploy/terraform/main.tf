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
    codedeploy = "http://localhost:9390"
  }
}

resource "aws_codedeploy_app" "shop" {
  name             = "shop"
  compute_platform = "Server"
}

resource "aws_codedeploy_deployment_config" "two_at_a_time" {
  deployment_config_name = "TwoAtATime"
  compute_platform       = "Server"

  minimum_healthy_hosts {
    type  = "HOST_COUNT"
    value = 2
  }
}

resource "aws_codedeploy_deployment_group" "prod" {
  app_name               = aws_codedeploy_app.shop.name
  deployment_group_name  = "prod"
  service_role_arn       = "arn:aws:iam::123456789012:role/codedeploy" # informational in OpenCodeDeploy
  deployment_config_name = aws_codedeploy_deployment_config.two_at_a_time.id

  # Targets: on-premises instances registered with OpenCodeDeploy by tag.
  on_premises_instance_tag_filter {
    key   = "env"
    type  = "KEY_AND_VALUE"
    value = "prod"
  }

  auto_rollback_configuration {
    enabled = true
    events  = ["DEPLOYMENT_FAILURE"]
  }

  tags = {
    # Lifecycle events wait for PutLifecycleEventHookExecutionStatus (CI or your agent).
    "openaws:lifecycle" = "external"
  }
}
