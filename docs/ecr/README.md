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

- API + registry: `http://localhost:9390` (AWS JSON 1.1 + `/v2/`)
- Web UI: `http://localhost:9391` (repositories, images, policies, pull-through rules)
- Metrics: `http://localhost:9392/metrics`
- Health: `http://localhost:8001/health` (non-local environments)

Push and pull with docker:

```bash
export AWS_ENDPOINT_URL=http://localhost:9390
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE          # seeded by the local config
export AWS_SECRET_ACCESS_KEY=dev-only-not-for-production

aws ecr create-repository --repository-name demo
aws ecr get-login-password | docker login --username AWS --password-stdin localhost:9390
docker tag busybox localhost:9390/demo:latest
docker push localhost:9390/demo:latest
```

> Docker requires HTTPS for non-localhost registries: configure `server.tls` or add the registry
> to Docker's `insecure-registries` daemon setting.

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

## Deploy

| How | Command |
|-----|---------|
| Helm | `helm install ecr deploy/helm/ecr --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set ecr.enabled=true --set ecr.secret.serverSecret=...` |

See [examples/ecr](../../examples/ecr/README.md) for more.
