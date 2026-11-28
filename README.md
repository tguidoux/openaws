# openaws

[![CI](https://github.com/tguidoux/openaws/actions/workflows/ci.yml/badge.svg)](https://github.com/tguidoux/openaws/actions/workflows/ci.yml)
[![Code Quality](https://github.com/tguidoux/openaws/actions/workflows/code-quality.yml/badge.svg)](https://github.com/tguidoux/openaws/actions/workflows/code-quality.yml)
[![Go Version](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Lightweight, self-hostable, AWS-API-compatible services.** Each openaws service speaks the real AWS wire
protocol, so the AWS CLI and SDKs work unchanged. Point `AWS_ENDPOINT_URL` at it and go. Every service is a
single small Go binary and distroless image. All services share the same libraries, configuration model, build
rules and Helm-based deployment.

## Services

| Service | AWS equivalent | Binary / image | Default ports (API / UI / metrics) | Docs |
|---------|----------------|----------------|-------------------------------------|------|
| **ssm** | Systems Manager: Parameter Store, KMS (local), Documents, Run Command, Session Manager | `ssm-server`, `ssm-agent` · `ghcr.io/tguidoux/openaws/ssm-server` | 9330 / 9331 / 9332 | [docs/ssm](docs/ssm/README.md) |
| **sqs** | Simple Queue Service: Standard and FIFO queues, DLQ, redrive | `sqs-server` · `ghcr.io/tguidoux/openaws/sqs-server` | 9324 / 9325 / 9326 | [docs/sqs](docs/sqs/README.md) |

All servers expose a health endpoint on port `8001` in non-local environments.

## Quickstart

```bash
git clone https://github.com/tguidoux/openaws.git && cd openaws

bazel run //apps/go/ssm/server:ssm-server   # SSM on :9330
bazel run //apps/go/sqs/server:sqs-server   # SQS on :9324
```

```bash
export AWS_DEFAULT_REGION=us-east-1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
aws --endpoint-url http://localhost:9324 sqs create-queue --queue-name demo
aws --endpoint-url http://localhost:9330 ssm put-parameter --name /demo --value hello --type String
```

Credentials, auth and storage backends are configured per service (see each service's `configuration.md`).

## Deploy

Every service is deployed the same way:

| How | Command |
|-----|---------|
| Docker | `docker run -p 9324:9324 ghcr.io/tguidoux/openaws/sqs-server:latest` |
| Compose | `docker compose -f examples/<svc>/docker-compose/docker-compose.with-creds.yml up` |
| Helm (one service) | `helm install <svc> deploy/helm/<svc> --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (several) | `helm install openaws deploy/helm/openaws --set sqs.enabled=true --set sqs.secret.serverSecret=...` |

Run `helm dependency build deploy/helm/<chart>` first. Every chart has the same values layout (`image`, `service.ports`,
`secret`, `persistence`, `ingress`, ..., and `config:` = the server config.yaml). See [docs/helm.md](docs/helm.md),
[examples/ssm](examples/ssm/README.md) and [examples/sqs](examples/sqs/README.md).

## Repository layout

```
apps/go/<svc>/server/    # <svc>-server (main.go, config.yaml, handlers, Web UI)
apps/go/ssm/agent/       # ssm-agent
pkgs/v1/common/          # shared libraries (config, credentials, environment, id, kv, logger)
pkgs/v1/<svc>/           # service domain packages
tools/                   # openaws_go_* Bazel macros, release tool, CI helpers, service scaffold
deploy/helm/             # openaws-common library chart, <svc> charts, openaws umbrella chart
examples/<svc>/          # Docker / Compose / Kubernetes / CLI examples
docs/<svc>/              # service documentation (see docs/adding-a-service.md)
```

## Development

```bash
bazel build //...        # build everything
bazel test //...         # all tests (nogo static analysis runs automatically)
bazel run //:gazelle     # regenerate BUILD files after adding Go files
bazel run //:go.clean    # after changing go.mod
```

Services are registered in [`services.yaml`](services.yaml). `bazel run //tools/services:check` checks that every
service follows the shared conventions (layout, ports, chart, image), and CI builds each registered service in a matrix.
Releases are per service: `bazel run //tools/release -- --service <svc>` creates the tag `<svc>/vX.Y.Z` and publishes
`ghcr.io/tguidoux/openaws/<svc>-server`. New services are generated with
`bazel run //tools/scaffold -- new <svc> ...` — see [docs/adding-a-service.md](docs/adding-a-service.md).

See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md).

## History

openaws merges [tguidoux/openssm](https://github.com/tguidoux/openssm) and
[tguidoux/opensqs](https://github.com/tguidoux/opensqs). Go import paths changed from
`github.com/tguidoux/open{ssm,sqs}/...` to `github.com/tguidoux/openaws/...`.

## License

[MIT](LICENSE)
