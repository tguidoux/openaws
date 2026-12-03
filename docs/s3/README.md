# OpenS3

OpenS3 is a self-hosted, Amazon S3-compatible object store. It speaks the S3 REST API (path-style and
virtual-hosted-style), so the AWS CLI (`aws s3`, `aws s3api`), the AWS SDKs and S3 tools work unchanged.

| Document | Description |
|----------|-------------|
| [API reference](api-reference.md) | Supported operations, headers and error codes |
| [Configuration](configuration.md) | Server configuration file format and options |
| [AGENTS.md](AGENTS.md) | Contributor guide (layout, patterns) |

Features: buckets (tags, policies, CORS, versioning), objects (metadata, tags, conditional reads and writes,
range and `partNumber` reads, copy), versioning with delete markers, multipart uploads (including
`UploadPartCopy`), `DeleteObjects`, `ListObjects`/`ListObjectsV2`/`ListObjectVersions` with delimiters and
pagination, flexible checksums (CRC32, CRC32C, CRC64NVME, SHA1, SHA256 — header or aws-chunked trailer),
Content-MD5, SigV4 header auth with streamed and aws-chunked signed payloads, presigned URLs, OpenIAM
enforcement with bucket policies, anonymous reads of public buckets (bucket policies granting `*`), and a web UI to browse, upload and download objects.

## Quick Start

```bash
bazel run //apps/go/s3/server:s3-server
```

- API: `http://localhost:9410` (S3 REST API)
- Web UI: `http://localhost:9411` (buckets, object browser, uploads, credentials)
- Metrics: `http://localhost:9412/metrics`
- Health: `http://localhost:8001/health` (non-local environments)

```bash
export AWS_ENDPOINT_URL=http://localhost:9410 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production  # config.yaml dev key
aws s3 mb s3://my-bucket
aws s3 cp ./file.bin s3://my-bucket/path/file.bin   # multipart above 8 MiB
aws s3 ls s3://my-bucket --recursive
aws s3 presign s3://my-bucket/path/file.bin --expires-in 3600
```

Public buckets work like on AWS: with a bucket policy granting `s3:GetObject` to `"Principal": "*"`, unsigned
requests (`curl http://localhost:9410/my-bucket/index.html`, `aws s3 cp --no-sign-request`, an nginx
`proxy_pass`) are served. See [anonymous access](configuration.md#auth-auth) (`s3.anonymousAccess`).

SDKs work with path-style addressing (`UsePathStyle: true` / `forcePathStyle: true`), or with
virtual-hosted-style when `s3.baseDomains` and a wildcard DNS entry are configured.

## Terraform

Manage buckets and objects with the official `hashicorp/aws` provider (v5 or v6): point the `s3` and `s3control`
endpoints at OpenS3 and use path-style addressing.

```hcl
provider "aws" {
  region                      = "us-east-1"
  access_key                  = "AKIA..."
  secret_key                  = "..."
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true
  s3_use_path_style           = true

  endpoints {
    s3        = "http://s3.localhost:9410"
    s3control = "http://s3.localhost:9410"
  }
}

resource "aws_s3_bucket" "assets" {
  bucket = "my-assets"
  tags   = { team = "web" }
}

resource "aws_s3_bucket_versioning" "assets" {
  bucket = aws_s3_bucket.assets.id
  versioning_configuration {
    status = "Enabled"
  }
}
```

Provider v6 reads and writes bucket tags through S3 Control, which the SDK sends to `<account-id>.<s3control host>`:
that name must resolve to OpenS3 (`*.localhost` does on most systems; otherwise use a wildcard DNS record).

Supported: `aws_s3_bucket`, `aws_s3_bucket_versioning`, `aws_s3_bucket_policy`, `aws_s3_bucket_cors_configuration`,
`aws_s3_object` and the `s3` state backend:

```hcl
terraform {
  backend "s3" {
    bucket                      = "tf-state"
    key                         = "prod/terraform.tfstate"
    region                      = "us-east-1"
    endpoints                   = { s3 = "http://localhost:9410" }
    use_path_style              = true
    skip_credentials_validation = true
    skip_requesting_account_id  = true
    skip_metadata_api_check     = true
    skip_region_validation      = true
  }
}
```

See the [API reference](api-reference.md#terraform) for the details.

Run it from [examples/s3/terraform](../../examples/s3/terraform/main.tf) against a local server (it uses the dev
key of `config.yaml`; pass your own with `-var access_key=... -var secret_key=...`):

```bash
cd examples/s3/terraform
terraform init && terraform apply
```

The web UI's **Terraform** tab shows this setup with the endpoint of the running server and the full example.
See [docs/terraform.md](../terraform.md) for a provider block covering every service.

## Deploy

| How | Command |
|-----|---------|
| Helm | `helm install s3 deploy/helm/s3 --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set s3.enabled=true --set s3.secret.serverSecret=...` |

See [examples/s3](../../examples/s3/README.md) for more.
