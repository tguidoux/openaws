# AGENTS.md

Guide for AI agents and human contributors working on the **openaws** monorepo: a collection of lightweight,
self-hostable, AWS-API-compatible services that share code, build rules and deployment.

Service-specific guides:

| Service | Guide | Code |
|---------|-------|------|
| ssm (Parameter Store, KMS, Documents, Run Command, Session Manager) | [docs/ssm/AGENTS.md](docs/ssm/AGENTS.md) | `apps/go/ssm`, `pkgs/v1/ssm` |
| sqs (Standard + FIFO queues, DLQ, redrive) | [docs/sqs/AGENTS.md](docs/sqs/AGENTS.md) | `apps/go/sqs`, `pkgs/v1/sqs` |
| cloudwatch (CloudWatch Metrics + Datadog, OTLP, Prometheus, StatsD intake) | [docs/cloudwatch/AGENTS.md](docs/cloudwatch/AGENTS.md) | `apps/go/cloudwatch`, `pkgs/v1/cloudwatch` |
| tickets (OpenTickets: Linear-style issue tracker with an AWS-style API) | [docs/tickets/AGENTS.md](docs/tickets/AGENTS.md) | `apps/go/tickets`, `pkgs/v1/tickets` |
| flags (OpenFlags: AppConfig + AppConfigData, targeting, rollouts, experiments) | [docs/flags/AGENTS.md](docs/flags/AGENTS.md) | `apps/go/flags`, `pkgs/v1/flags` |

Build-system details also live in `.github/copilot-instructions.md`.

## Golden Rules

1. **Search before writing.** Look at how the other service already solves the problem and reuse/copy its pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common` (libraries) — never
   import one service's packages from another service.
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies (`bazel test //...`).
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the AWS API reference
   (services without an AWS counterpart, like tickets, follow AWS conventions and their own API reference).
6. **Keep docs and agent instructions in sync** in the same change.

## Layout

```
apps/go/<svc>/server/        # <svc>-server binary + image (main.go, config.yaml, handlers/, ui/, ...)
apps/go/ssm/agent/           # ssm-agent binary + image
apps/go/sqs/playground/      # SQS SDK examples
apps/go/tickets/server/      # tickets-server: OpenTickets API + Linear-style web UI
apps/go/flags/playground/    # OpenFlags Go SDK example
apps/go/console/server/      # optional openaws console: one UI for registered services, onboarding, access keys
apps/go/cli/                 # openaws CLI: credentials + onboarding without a UI
pkgs/v1/common/              # shared libraries: config, credentials, environment, id, kv, logger
pkgs/v1/server/              # shared server components: health, metrics, middleware (SigV4, rate limit), tls, serverbase, ui,
                             #   admin (token-protected credentials API), console (registration + console.Setup)
pkgs/v1/<svc>/               # service domain packages (ssm/*, sqs/queue/*, cloudwatch/*, flags/{eval,schema,client}); shared kv+credentials live in common
services.yaml                # service registry (name, ports, images) — source of truth for CI and releases
tools/                       # openaws_go_* Bazel macros, release tool, services check, CI helpers
deploy/helm/openaws-common/  # Helm library chart shared by all services
deploy/helm/<svc>/           # thin Helm chart per service (values: shared layout + `config:`)
deploy/helm/console/         # console chart
deploy/helm/openaws/         # umbrella chart (<svc>.enabled, console.enabled, global.openaws.token)
apps/docker_compose/openaws/ # local stack from source: bazel run //apps/docker_compose/openaws:stack.up
examples/<svc>/              # Docker, Compose, Kubernetes, CLI examples
docs/<svc>/                  # service docs (architecture, api-reference, configuration, protocol, ...)
```

## Conventions shared by every service

- Go module `github.com/tguidoux/openaws`; Bazel macros `openaws_go_library`, `openaws_go_binary`,
  `openaws_go_test`, `openaws_go_image` from `//tools/rules/golang:defs.bzl`.
- Binaries `<svc>-server`, images `ghcr.io/tguidoux/openaws/<svc>-server`, release tags `<svc>/vX.Y.Z`.
- Each server: `main.go`, `config.go` + `config.yaml` (loaded through `pkgs/v1/common/config`, `SECTION__KEY`
  env overrides), and the shared components from `pkgs/v1/server` (health, metrics, SigV4 auth + rate limiting
  middleware, TLS, Web UI base). Each service only adds its actions, wire-format error writer, metrics and pages.
  See [docs/server-components.md](docs/server-components.md).
- Each server calls `console.Setup` (`pkgs/v1/server/console`) on its API handler and has an `openaws:` config
  section. This gives it the optional admin API and console registration. Both stay off without `openaws.token`.
  The console, the CLI and each service UI are all optional, so never make a service depend on them.
  See [docs/console.md](docs/console.md).
- UI templates use root-relative links (`/queues/...`): the console proxy rewrites them. In JS, build URLs with
  `uiPath('/api/...')` from the shared `app.js`.
- Tests live in `tests/` subfolders and use testify. Run `bazel run //:gazelle` after adding files/packages.

## Adding a new service

Mirror an existing service, register it in `services.yaml`, and make `bazel run //tools/services:check` pass — or just generate everything with the scaffold:

```bash
bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "AWS <Service>"
```

See [docs/adding-a-service.md](docs/adding-a-service.md) for the full walkthrough:
1. `apps/go/<svc>/server` (copy the structure of `apps/go/sqs/server`).
2. Domain code in `pkgs/v1/<svc>/...`; reuse `pkgs/v1/common/*`.
3. Helm chart `deploy/helm/<svc>` (copy `deploy/helm/sqs`: Chart.yaml + values.yaml `config:` + `templates/all.yaml`),
   add it to `deploy/helm/openaws` and `deploy/helm/test.sh`; docs `docs/<svc>`, examples `examples/<svc>`.
4. Add the service to `services.yaml` (ports, images) and to the `README.md` services table; release it with
   `bazel run //tools/release -- --service <svc>`.

## Documentation Maintenance

| File | Update when |
|------|-------------|
| `AGENTS.md`, `.github/copilot-instructions.md` | Monorepo layout, shared conventions, build system change |
| `docs/adding-a-service.md` | Scaffold or service conventions change |
| `docs/<svc>/AGENTS.md` | Service layout, patterns, common tasks change |
| `docs/<svc>/*` | Service API, configuration, architecture, protocol change |
| `README.md` | Services, features, quickstart change |
| `CHANGELOG.md` | Any user-facing change |
