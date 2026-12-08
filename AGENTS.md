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
| iam (OpenIAM: IAM + STS, enforced on every service when enabled) | [docs/iam/AGENTS.md](docs/iam/AGENTS.md) | `apps/go/iam`, `pkgs/v1/iam`, `pkgs/v1/common/iampolicy`, `pkgs/v1/server/iamauth` |
| ecr (OpenECR: Docker/OCI image registry, ECR API + /v2/, lifecycle, pull-through) | [docs/ecr/AGENTS.md](docs/ecr/AGENTS.md) | `apps/go/ecr`, `pkgs/v1/ecr` |
| s3 (OpenS3: S3 REST API, buckets, objects, versioning, multipart, presigned URLs) | [docs/s3/AGENTS.md](docs/s3/AGENTS.md) | `apps/go/s3`, `pkgs/v1/s3` |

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
pkgs/v1/common/              # shared libraries: config, credentials, environment, iampolicy (IAM policy evaluator), id, kv, logger
pkgs/v1/server/              # shared server components: health, metrics, middleware (SigV4, rate limit), tls, serverbase, ui,
                             #   admin (token-protected credentials API), console (registration + console.Setup),
                             #   iamauth (OpenIAM client + request authorization)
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
- Each server enforces OpenIAM when `openaws.iam.url` is set: `iamauth.Setup` in `main.go`, `iam.Apply(&authOpts)`
  in `auth_middleware.go`, and an `iam_authorizer.go` mapping each request to `<svc>:<Action>` + resource ARNs.
  Without the URL nothing changes. See [docs/iam/README.md](docs/iam/README.md).
- Each service UI requires a sign-in: `SetAuth(iamauth.UIAuth(...))` on the UI server in `main.go` (a UI without
  it denies every request; `tools/services:check` enforces it). See
  [docs/server-components.md](docs/server-components.md#ui-sign-in).
- Each service UI has a **Terraform** tab (`sharedui.TerraformRoutes`): the `hashicorp/aws` provider block pointed
  at the server's URL and the service's `examples/<svc>/terraform/main.tf`, embedded so the tab cannot drift. Update
  the example (and so the tab) whenever the service's Terraform resources change; `tools/services:check` enforces it.
- Each server serves its `llm.txt` (LLM-oriented API docs) at `/llm.txt` and `/llms.txt`, on the API and UI ports,
  without authentication: `serverbase.WithLLMDoc(llmDoc, apiHandler)` after `console.Setup` and
  `SetLLMDoc(llmDoc)` on the UI server. Update it in the same change as any API change. The console serves its own.
- UI templates use root-relative links (`/queues/...`): the console proxy rewrites them. In JS, build URLs with
  `uiPath('/api/...')` from the shared `app.js`.
- UI tables sit in `<div class="table-wrap">` (never a bare table) and long values use `cell-wrap`, `{{copyCell}}`
  or `cell-clamp`, so the page never scrolls sideways. See
  [docs/server-components.md](docs/server-components.md#long-values).
- List pages offer row selection with bulk actions: one `form[data-bulk]` around the table, `{{selectCell}}` per
  row, `{{bulkBar}}` with one button per action, and a handler built on `ui.ParseBulk` that applies the action to
  every selected row and reports the ones the engine refused. See
  [docs/server-components.md](docs/server-components.md#row-selection-and-bulk-actions).
- Every UI page gets the shared **Refresh** control in its panel header (in-place re-render, auto-refresh per
  service): use delegated listeners or `openaws:refresh` in page scripts, `Base.DefaultRefresh` for live services and
  `Page.HideRefreshControl` on static pages. See
  [docs/server-components.md](docs/server-components.md#refresh-control).
- Tests live in `tests/` subfolders and use testify. Run `bazel run //:gazelle` after adding files/packages.

## The service pattern (every service, enforced by `bazel run //tools/services:check`)

New services must look exactly like the existing ones. **Always start from the scaffold** — it generates this
pattern — and use the newest services (`tickets`, `flags`) as the reference for anything it does not cover.

| Piece | Pattern |
|-------|---------|
| Server | `apps/go/<svc>/server/`: `main.go` (config → storage → credentials seeding → engine → middleware chain → `console.Setup` → `serverbase.WithLLMDoc` → `serverbase` API server + health/UI/metrics servers → graceful shutdown), `config.go`, `config.yaml`, `auth_middleware.go`, `iam_authorizer.go` (OpenIAM mapper; not in iam itself), `storage.go`, `llm.txt` + `llmdoc.go`, `handlers/`, `ui/`, optional `startup_*.go` seeding |
| LLM docs | `apps/go/<svc>/server/llm.txt`: plain-text API guide for LLMs/agents (endpoint, SigV4, protocol, every action with key parameters, examples, doc links), embedded by `llmdoc.go`, served without sign-in at `/llm.txt` and `/llms.txt` on the API (`serverbase.WithLLMDoc`) and UI (`SetLLMDoc`). The check fails when an action of `docs/<svc>/api-reference.md` is missing from it: update it with every API change |
| Config sections | `server`, `<svc>`, `log`, `health`, `ui`, `metrics`, `environment`, `requestLogging` (default on), `rateLimit` (default off), `auth` (default on, `initialCredentials`), `openaws` (`token`, `console`, `iam`) |
| Storage | `<svc>.storageType`: `memory` \| `sqlite` \| `badger` \| `postgres` through `pkgs/v1/common/kv` + `pkgs/v1/common/credentials`, opened in `storage.go` (`openStorage`); the domain engine takes a `kv.Store` |
| Domain | `pkgs/v1/<svc>`: `New(store kv.Store, opts Options) *Engine`; no HTTP or wire-format code |
| Middleware | `RequestLogger` → SigV4 `Auth` (+ OpenIAM via `iamauth.Setup`/`Apply`) → rate limiter (`pkgs/v1/server/middleware`), then `console.Setup` |
| Helm | `deploy/helm/<svc>`: `Chart.yaml`, `values.yaml` (`config:` mirrors `config.yaml`), `values.prod.yaml` (sqlite + persistence), `templates/all.yaml`, `templates/NOTES.txt`; dependency of the umbrella chart; listed in `deploy/helm/test.sh` |
| Docs | `docs/<svc>/`: `README.md` (with a `## Terraform` section), `configuration.md`, `AGENTS.md` (+ `api-reference.md` once actions exist) |
| Examples | `examples/<svc>/`: `README.md`, `docker-compose/docker-compose.yml`, `kubernetes/k8s.yaml`, `commands/quick-start.sh` (+ `terraform/main.tf` and its `terraform/example.go` embed when Terraform resources exist) |
| UI tabs | `apps/go/<svc>/server/ui`: the shared Credentials, Metrics and **Terraform** tabs (`sharedui.TerraformRoutes` with `Example: terraform.MainTF` from `examples/<svc>/terraform`, or `Unsupported:` when the service has no `hashicorp/aws` resources) |
| Stacks | runs in `apps/docker_compose/openaws` (image in `BUILD.bazel` + service in `docker-compose.yml`) and `examples/openaws/docker-compose.yml`, registered with the console |
| Registry | `services.yaml`, root `BUILD.bazel` `service_files`, README services table, `CHANGELOG.md` |

When you change the pattern (a new shared config section, a new required file, ...), change it **everywhere in the
same PR**: every existing service, the scaffold templates (`tools/scaffold/templates`), `tools/services/check.go`,
this file, `.github/copilot-instructions.md` and `docs/adding-a-service.md`.

## Adding a new service

Generate it with the scaffold (do not copy a service by hand), then make `bazel run //tools/services:check`,
`deploy/helm/test.sh` and `tools/scaffold/e2e.sh` pass:

```bash
bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "AWS <Service>"
```

See [docs/adding-a-service.md](docs/adding-a-service.md) for the full walkthrough:
1. The scaffold creates every piece of the pattern above and registers the service everywhere (registry, umbrella
   chart, `deploy/helm/test.sh`, README, both compose stacks).
2. Implement actions in `apps/go/<svc>/server/handlers` and the domain logic in `pkgs/v1/<svc>` (on the `kv.Store`);
   reuse `pkgs/v1/common/*` and `pkgs/v1/server/*`.
3. Write `docs/<svc>/api-reference.md`, fill `docs/<svc>/AGENTS.md` and the examples, add a `CHANGELOG.md` entry.
4. It is released with every other service by the **Release all** workflow (`bazel run //tools/release -- --all vX.Y.Z`),
   or alone with `bazel run //tools/release -- --service <svc>` (or the Release (single service) workflow).

## Documentation Maintenance

| File | Update when |
|------|-------------|
| `AGENTS.md`, `.github/copilot-instructions.md` | Monorepo layout, shared conventions, build system change |
| `docs/adding-a-service.md` | Scaffold or service conventions change |
| `tools/scaffold/templates`, `tools/services/check.go` | The service pattern changes (keep new services identical to existing ones) |
| `docs/<svc>/AGENTS.md` | Service layout, patterns, common tasks change |
| `docs/<svc>/*` | Service API, configuration, architecture, protocol change |
| `apps/go/<svc>/server/llm.txt` | Service API, auth, protocol or endpoints change (served at `/llm.txt`) |
| `README.md` | Services, features, quickstart change |
| `CHANGELOG.md` | Any user-facing change |
