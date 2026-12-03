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
    cloudwatch = "http://localhost:9340"
  }
}

# Evaluated by OpenCloudWatch against the stored metrics (PutMetricData, Datadog,
# OTLP, remote_write, StatsD). Alarm actions are recorded in the history, not delivered.
resource "aws_cloudwatch_metric_alarm" "high_latency" {
  alarm_name          = "api-high-latency"
  alarm_description   = "p99 latency above 500 ms for 3 of 5 minutes"
  namespace           = "MyApp"
  metric_name         = "Latency"
  dimensions          = { Service = "api" }
  extended_statistic  = "p99"
  period              = 60
  evaluation_periods  = 5
  datapoints_to_alarm = 3
  threshold           = 500
  comparison_operator = "GreaterThanThreshold"
  treat_missing_data  = "notBreaching"
  tags = {
    team = "platform"
  }
}

# Metric math: error rate in percent.
resource "aws_cloudwatch_metric_alarm" "error_rate" {
  alarm_name          = "api-error-rate"
  comparison_operator = "GreaterThanOrEqualToThreshold"
  evaluation_periods  = 2
  threshold           = 5

  metric_query {
    id          = "rate"
    expression  = "100 * errors / requests"
    label       = "Error rate"
    return_data = true
  }

  metric_query {
    id = "errors"
    metric {
      namespace   = "MyApp"
      metric_name = "Errors"
      period      = 60
      stat        = "Sum"
    }
  }

  metric_query {
    id = "requests"
    metric {
      namespace   = "MyApp"
      metric_name = "Requests"
      period      = 60
      stat        = "Sum"
    }
  }
}
