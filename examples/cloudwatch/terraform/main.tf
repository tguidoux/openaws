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

# A dashboard in the CloudWatch dashboard body format. OpenCloudWatch stores the
# body byte for byte, so `terraform plan` stays clean. One widget can mix every
# query language: CloudWatch metrics, metric math, Metrics Insights SQL and PromQL
# (an openaws extension: "queryLanguage" = "PromQL", ignored by the AWS console).
resource "aws_cloudwatch_dashboard" "service" {
  dashboard_name = "my-service"
  dashboard_body = jsonencode({
    start          = "-PT3H"
    periodOverride = "auto"
    variables = [{
      type         = "property"
      property     = "Service"
      inputType    = "select"
      id           = "service"
      label        = "Service"
      defaultValue = "api"
      visible      = true
    }]
    widgets = [
      {
        type   = "metric"
        x      = 0
        y      = 0
        width  = 12
        height = 6
        properties = {
          title  = "Latency and error rate"
          region = "us-east-1"
          view   = "timeSeries"
          period = 60
          metrics = [
            ["MyApp", "Latency", "Service", "api", { stat = "p99", label = "p99 latency" }],
            ["MyApp", "Errors", "Service", "api", { stat = "Sum", id = "errors", visible = false }],
            ["MyApp", "Requests", "Service", "api", { stat = "Sum", id = "requests", visible = false }],
            [{ expression = "100 * errors / requests", label = "Error rate (%)", yAxis = "right" }],
          ]
          annotations = {
            horizontal = [{ label = "SLO", value = 500 }]
            alarms     = [aws_cloudwatch_metric_alarm.high_latency.arn]
          }
        }
      },
      {
        type   = "metric"
        x      = 12
        y      = 0
        width  = 12
        height = 6
        properties = {
          title  = "Top 10 services by latency (Metrics Insights)"
          region = "us-east-1"
          view   = "bar"
          metrics = [
            [{ expression = "SELECT AVG(Latency) FROM SCHEMA(MyApp, Service) GROUP BY Service ORDER BY AVG() DESC LIMIT 10" }],
          ]
        }
      },
      {
        type   = "metric"
        x      = 0
        y      = 6
        width  = 12
        height = 6
        properties = {
          title  = "HTTP requests per second (PromQL)"
          region = "us-east-1"
          view   = "timeSeries"
          metrics = [
            [{ expression = "sum by (job) (rate(http_requests_total[5m]))", queryLanguage = "PromQL" }],
          ]
        }
      },
      {
        type   = "alarm"
        x      = 12
        y      = 6
        width  = 6
        height = 6
        properties = {
          title  = "Alarms"
          alarms = [aws_cloudwatch_metric_alarm.high_latency.arn, aws_cloudwatch_metric_alarm.error_rate.arn]
        }
      },
      {
        type   = "text"
        x      = 18
        y      = 6
        width  = 6
        height = 6
        properties = {
          markdown = "## my-service\nRunbook: see the team wiki."
        }
      },
    ]
  })
}

output "dashboard_arn" {
  value = aws_cloudwatch_dashboard.service.dashboard_arn
}
