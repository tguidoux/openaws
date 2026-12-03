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
| **s3** | Simple Storage Service (S3 REST API: buckets, objects, multipart uploads, versioning, presigned URLs) | `s3-server` · `ghcr.io/tguidoux/openaws/s3-server` | 9410 / 9411 / 9412 | [docs/s3](docs/s3/README.md) |
| **ecr** | EC2 Container Registry (Docker/OCI image registry) | `ecr-server` · `ghcr.io/tguidoux/openaws/ecr-server` | 9400 / 9401 / 9402 | [docs/ecr](docs/ecr/README.md) |
| **codedeploy** | AWS CodeDeploy | `codedeploy-server` · `ghcr.io/tguidoux/openaws/codedeploy-server` | 9390 / 9391 / 9392 | [docs/codedeploy](docs/codedeploy/README.md) |
| **iam** | OpenIAM: Identity and Access Management (users, groups, roles, managed/inline policies, permissions boundaries, access keys) + STS (AssumeRole, session tokens); when enabled, enforces IAM policies on every other service | `iam-server` · `ghcr.io/tguidoux/openaws/iam-server` | 9380 / 9381 / 9382 | [docs/iam](docs/iam/README.md) |
| **cloudwatch** | CloudWatch Metrics (PutMetricData, ListMetrics, GetMetricData, GetMetricStatistics) plus Datadog, OpenTelemetry (OTLP HTTP/gRPC), Prometheus remote_write and StatsD intakes and a Prometheus query API for Grafana | `cloudwatch-server` · `ghcr.io/tguidoux/openaws/cloudwatch-server` | 9340 / 9341 / 9342 (+ OTLP/gRPC 4317, StatsD 8125/udp) | [docs/cloudwatch](docs/cloudwatch/README.md) |
| **tickets** | OpenTickets: Linear-style issue tracking (workspaces, teams, issues, projects, cycles, webhooks) with an AWS-style API | `tickets-server` · `ghcr.io/tguidoux/openaws/tickets-server` | 9350 / 9351 / 9352 | [docs/tickets](docs/tickets/README.md) |
| **flags** | AppConfig + AppConfigData feature flags, with GrowthBook-style targeting rules, rollouts and experiments (OpenFlags) | `flags-server` · `ghcr.io/tguidoux/openaws/flags-server` | 9370 / 9371 / 9372 | [docs/flags](docs/flags/README.md) |

All servers expose a health endpoint on port `8001` in non-local environments.

**Docs for LLMs and agents:** every service (and the console) serves a plain-text guide to its API at `/llm.txt`
(alias `/llms.txt`) on its API and UI ports, without sign-in: endpoint, SigV4, protocol, every action with its key
parameters, examples and doc links. Give an agent `http://localhost:9324/llm.txt` and it can use OpenSQS.

### Optional: console, onboarding and credentials management

| Component | What it is |
|-----------|------------|
| **openaws console** (`ghcr.io/tguidoux/openaws/console`, port 9320) | One web UI for every service that registers with it: the same look for each service, onboarding (console password, first access key, display name, default region and account), and access keys that work on every service. Services register themselves, and services that are not running are not shown. |
| **Admin API** (`/openaws/admin/v1/` on each service) | Manage access keys over HTTP, no UI needed. Enabled by the shared `openaws.token`. |
| **`openaws` CLI** (`apps/go/cli`) | `openaws credentials create/list/delete`, `openaws onboard`. |
| **OpenIAM enforcement** (`openaws.iam.url`) | Every service authenticates access keys with [OpenIAM](docs/iam/README.md) and authorizes each request (`sqs:SendMessage` on a queue ARN, `ssm:GetParameter` on a parameter, ...) against IAM policies, permissions boundaries, session policies and resource policies. |

All of these are optional, and so is each service's own UI. See [docs/console.md](docs/console.md).

Infrastructure as code works with the official Terraform `hashicorp/aws` provider and custom endpoints: see
[docs/terraform.md](docs/terraform.md).

## Quickstart

```bash
git clone https://github.com/tguidoux/openaws.git && cd openaws

bazel run //apps/go/ssm/server:ssm-server   # SSM on :9330
bazel run //apps/go/sqs/server:sqs-server   # SQS on :9324
bazel run //apps/go/cloudwatch/server:cloudwatch-server   # CloudWatch + Datadog/OTLP/Prometheus/StatsD on :9340
bazel run //apps/go/tickets/server:tickets-server   # OpenTickets on :9350, UI on :9351
bazel run //apps/go/flags/server:flags-server   # OpenFlags (AppConfig) on :9370, UI on :9371
bazel run //apps/go/iam/server:iam-server   # OpenIAM (IAM + STS) on :9380, UI on :9381
```

```bash
export AWS_DEFAULT_REGION=us-east-1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
aws --endpoint-url http://localhost:9324 sqs create-queue --queue-name demo
aws --endpoint-url http://localhost:9340 cloudwatch put-metric-data --namespace demo --metric-name hits --value 1
aws --endpoint-url http://localhost:9330 ssm put-parameter --name /demo --value hello --type String
```

Credentials, auth and storage backends are configured per service (see each service's `configuration.md`).
`curl http://localhost:9324/llm.txt` prints the API guide of a service for an LLM or agent.

## Deploy

Every service is deployed the same way:

| How | Command |
|-----|---------|
| Docker | `docker run -p 9324:9324 ghcr.io/tguidoux/openaws/sqs-server:latest` |
| Compose | `docker compose -f examples/<svc>/docker-compose/docker-compose.yml up` (ssm/sqs: `docker-compose.with-creds.yml`) |
| Helm (one service) | `helm install <svc> deploy/helm/<svc> --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (several) | `helm install openaws deploy/helm/openaws --set sqs.enabled=true --set sqs.secret.serverSecret=...` |
| Helm + console | add `--set global.openaws.token.value=$(openssl rand -hex 32) --set console.enabled=true --set global.openaws.consoleEnabled=true`: every enabled service registers with the console |
| Compose + console | `OPENAWS_TOKEN=$(openssl rand -hex 32) docker compose -f examples/openaws/docker-compose.yml up` |
| Local stack from source | `bazel run //apps/docker_compose/openaws:stack.up` (builds console, sqs, ssm, cloudwatch, tickets and flags images from your working tree, loads them into Docker and starts the compose stack; `:stack.down` to remove it) |

Run `helm dependency build deploy/helm/<chart>` first. Every chart has the same values layout (`image`, `service.ports`,
`secret`, `persistence`, `ingress`, ..., and `config:` = the server config.yaml). See [docs/helm.md](docs/helm.md),
[examples/ssm](examples/ssm/README.md), [examples/sqs](examples/sqs/README.md),
[examples/cloudwatch](examples/cloudwatch/README.md), [examples/tickets](examples/tickets/README.md) and
[examples/flags](examples/flags/README.md).

## Repository layout

```
apps/go/<svc>/server/    # <svc>-server (main.go, config.yaml, handlers, Web UI)
apps/go/ssm/agent/       # ssm-agent
apps/go/console/server/  # optional openaws console (one UI for all registered services, onboarding)
apps/go/cli/             # openaws CLI (credentials and onboarding without a UI)
pkgs/v1/common/          # shared libraries (config, credentials, environment, id, kv, logger)
pkgs/v1/<svc>/           # service domain packages
tools/                   # openaws_go_* Bazel macros, release tool, CI helpers, service scaffold
deploy/helm/             # openaws-common library chart, <svc> charts, console chart, openaws umbrella chart
examples/<svc>/          # Docker / Compose / Kubernetes / CLI examples (examples/openaws: full stack + console)
docs/<svc>/              # service documentation (see docs/adding-a-service.md)
```

## Development

```bash
bazel run //apps/docker_compose/openaws:stack.up    # console + sqs + ssm + cloudwatch + tickets + flags from local code (http://localhost:9320)
bazel run //apps/docker_compose/openaws:stack.down  # tear it down
bazel build //...        # build everything
bazel test //...         # all tests (nogo static analysis runs automatically)
bazel run //:gazelle     # regenerate BUILD files after adding Go files
bazel run //:go.clean    # after changing go.mod
```

Services are registered in [`services.yaml`](services.yaml). `bazel run //tools/services:check` checks that every
service follows the shared conventions (layout, ports, chart, image), and CI builds each registered service in a matrix.
Releases: the **Release all** workflow (`bazel run //tools/release -- --all vX.Y.Z`) releases every service and
component at one version. It creates the tags `vX.Y.Z` and `<svc>/vX.Y.Z`, the images
`ghcr.io/tguidoux/openaws/<image>:vX.Y.Z`, the Helm charts and a GitHub Release. To release a single service, use
`bazel run //tools/release -- --service <svc>` (tag `<svc>/vX.Y.Z`). New services are generated with
`bazel run //tools/scaffold -- new <svc> ...` — see [docs/adding-a-service.md](docs/adding-a-service.md).

See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md).

## History

openaws merges [tguidoux/openssm](https://github.com/tguidoux/openssm) and
[tguidoux/opensqs](https://github.com/tguidoux/opensqs). Go import paths changed from
`github.com/tguidoux/open{ssm,sqs}/...` to `github.com/tguidoux/openaws/...`.

## License

[MIT](LICENSE)
