# OpenECR

OpenECR is a self-hosted, AWS-API-compatible Docker/OCI image registry. It speaks the Amazon ECR
API (AWS JSON 1.1, `X-Amz-Target: AmazonEC2ContainerRegistry_V20150921.<Action>`, SigV4 service
`ecr`) **and** the OCI Distribution API (`/v2/`), so `aws ecr` and `docker login / push / pull`
work unchanged against a custom endpoint.

| Document | Description |
|----------|-------------|
| [Configuration](configuration.md) | Server configuration file format and options |
| [API reference](api-reference.md) | Every implemented ECR action and the /v2/ endpoint |
| [Architecture](architecture.md) | How the engine, blob store and registry endpoint fit together |
| [AGENTS](AGENTS.md) | Guide for AI agents and contributors |

## Quick Start

```bash
bazel run //apps/go/ecr/server:ecr-server
```

- API + registry: `http://localhost:9400` (AWS JSON 1.1 + `/v2/`)
- Web UI: `http://localhost:9401` (repositories, images, policies, pull-through rules)
- Metrics: `http://localhost:9402/metrics`
- Health: `http://localhost:8001/health` (non-local environments)

Push and pull with docker:

```bash
export AWS_ENDPOINT_URL=http://localhost:9400
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE          # seeded by the local config
export AWS_SECRET_ACCESS_KEY=dev-only-not-for-production

aws ecr create-repository --repository-name demo
aws ecr get-login-password | docker login --username AWS --password-stdin localhost:9400
docker tag busybox localhost:9400/demo:latest
docker push localhost:9400/demo:latest
```

> Docker requires HTTPS for non-localhost registries: configure `server.tls`, put a TLS reverse
> proxy in front, or add the registry to Docker's `insecure-registries` daemon setting.

### Static login and create-on-push

`get-login-password` tokens expire after `authTokenTtlHours`. With `ecr.registryBasicAuth: true`
the registry also accepts the access key itself, which suits CI, k3s `registries.yaml` and
Kubernetes pull secrets:

```bash
docker login --username "$AWS_ACCESS_KEY_ID" --password "$AWS_SECRET_ACCESS_KEY" localhost:9400
```

Temporary credentials (OpenIAM STS: `AssumeRole`, `AssumeRoleWithWebIdentity` / IRSA) are accepted
too when the client sends the session token in the `X-Amz-Security-Token` header next to the basic
auth; their expiry and the role's policies apply. `docker login` cannot send that header: with
temporary credentials, use `aws ecr get-login-password` (`GetAuthorizationToken`), whose token
carries the session token and expires with it.

The key is authenticated like a SigV4 request (by OpenIAM when enabled) and every request is
authorized per action, so a pull-only key (`ecr:BatchGetImage`, `ecr:GetDownloadUrlForLayer`) can
only pull. With `ecr.createOnPush: true` the first push to a missing repository creates it,
authorized as `ecr:CreateRepository`; `docker push` / `crane` / `oci_push` then need no
`create-repository` step.

## Features

- **Repositories**: create, describe, delete (with `force`), tag immutability (`MUTABLE` /
  `IMMUTABLE`), scan-on-push, encryption configuration, resource tags.
- **Images**: `PutImage`, `ListImages`, `DescribeImages`, `BatchGetImage`, `BatchDeleteImage`,
  `BatchCheckLayerAvailability`, `GetDownloadUrlForLayer`; Docker schema2, manifest lists, OCI
  image manifests and indexes.
- **Registry endpoint**: the OCI Distribution API on the API port — manifests, blobs, chunked and
  monolithic uploads, cross-repo mounts, `/v2/_catalog`, `/v2/<name>/tags/list`; authenticated by
  the ECR authorization token (`aws ecr get-login-password`).
- **Policies**: repository resource policies (evaluated by OpenIAM), registry policy,
  replication configuration (stored).
- **Lifecycle**: lifecycle policies with preview and a background evaluator
  (`imageCountMoreThan`, `sinceImagePushed`, tag status/prefix/pattern rules).
- **Scanning**: `StartImageScan` / `DescribeImageScanFindings` return COMPLETE with empty
  findings (no real scanner).
- **Pull-through cache**: rules that lazily pull `<prefix>/<upstream-repo>` from Docker Hub,
  GHCR, Quay, ECR Public or any OCI registry.
- **Blob GC**: background mark-and-sweep of unreferenced blobs, stale upload expiry.
- **Storage**: metadata in the shared kv store (memory, SQLite, Badger, PostgreSQL); blobs in a
  pluggable store (filesystem, S3-compatible, memory).

## Terraform

Manage repositories with the official `hashicorp/aws` provider (v5 or v6): point the `ecr` endpoint at OpenECR.

```hcl
provider "aws" {
  region                      = "us-east-1"
  access_key                  = "AKIA..."
  secret_key                  = "..."
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true

  endpoints {
    ecr = "http://localhost:9400"
  }
}

resource "aws_ecr_repository" "app" {
  name                 = "my-app"
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }
}
```

Supported: `aws_ecr_repository`, `aws_ecr_repository_policy`, `aws_ecr_lifecycle_policy`,
`aws_ecr_registry_policy`, `aws_ecr_pull_through_cache_rule`, and the `aws_ecr_repository` /
`aws_ecr_authorization_token` data sources. `repository_url` is `<ecr.registryHost>/<name>`, ready for
`docker push`.

Run it from [examples/ecr/terraform](../../examples/ecr/terraform/main.tf) against a local server (it uses the dev
key of `config.yaml`; pass your own with `-var access_key=... -var secret_key=...`):

```bash
cd examples/ecr/terraform
terraform init && terraform apply
```

The web UI's **Terraform** tab shows this setup with the endpoint of the running server and the full example.
See [docs/terraform.md](../terraform.md) for a provider block covering every service.

## Deploy

| How | Command |
|-----|---------|
| Helm | `helm install ecr deploy/helm/ecr --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set ecr.enabled=true --set ecr.secret.serverSecret=...` |

See [examples/ecr](../../examples/ecr/README.md) for more.
