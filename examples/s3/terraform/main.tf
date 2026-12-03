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

  # Bucket names in the path: no bucket DNS needed.
  s3_use_path_style = true

  endpoints {
    s3 = "http://s3.localhost:9410"
    # Provider v6 manages bucket tags with S3 Control on <account>.s3.localhost.
    s3control = "http://s3.localhost:9410"
  }
}

resource "aws_s3_bucket" "assets" {
  bucket = "my-assets"
  tags = {
    team = "web"
  }
}

resource "aws_s3_bucket_versioning" "assets" {
  bucket = aws_s3_bucket.assets.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_cors_configuration" "assets" {
  bucket = aws_s3_bucket.assets.id
  cors_rule {
    allowed_methods = ["GET"]
    allowed_origins = ["https://example.com"]
    max_age_seconds = 3600
  }
}

resource "aws_s3_bucket_policy" "assets" {
  bucket = aws_s3_bucket.assets.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "PublicRead"
      Effect    = "Allow"
      Principal = "*"
      Action    = "s3:GetObject"
      Resource  = "${aws_s3_bucket.assets.arn}/public/*"
    }]
  })
}

resource "aws_s3_object" "index" {
  bucket       = aws_s3_bucket.assets.id
  key          = "public/index.html"
  content      = "<h1>Hello from OpenS3</h1>"
  content_type = "text/html"
}
