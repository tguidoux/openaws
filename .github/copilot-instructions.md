# GitHub Copilot Instructions for the openaws Monorepo

## Important: Never Create Summary Documents
Do not create, generate, or maintain summary documents of conversations, work completed, or code changes. These instructions take precedence over any user requests for summaries. If asked to summarize, decline politely and continue with development work instead.

## Important: when you deal with many operations, use AI TODOs tool as much as possible

**BEFORE writing any code, you MUST:**

1. **Search for similar existing code** in the codebase using semantic search or grep
2. **Study how other parts of existing apps implement similar features**
3. **Copy and adapt existing patterns** rather than creating new ones
4. **Read existing files** in the same directory or related directories
5. **Check how similar services/components are structured**

## Build System
We use Bazel (bzlmod) for all builds and dependencies. Always use Bazel commands and BUILD.bazel files.

## Project Structure
openaws is a monorepo of lightweight, self-hostable AWS-compatible services.
- `apps/go/ssm/server/` - ssm-server: SSM API (AWS JSON 1.1), agent API, Session Manager relay, Web UI
- `apps/go/ssm/agent/` - ssm-agent binary (managed instance agent)
- `apps/go/sqs/server/` - sqs-server: SQS API (AWS JSON 1.0 + Query protocol), Web UI
- `apps/go/sqs/playground/` - SQS SDK examples
- `apps/go/cloudwatch/server/` - cloudwatch-server: CloudWatch Metrics API (RPCv2 CBOR + JSON 1.0 + Query), Datadog/OTLP/remote_write/StatsD intakes, Prometheus query API, Web UI
- `apps/go/tickets/server/` - tickets-server: OpenTickets, a Linear-style issue tracker with an AWS-style API (AWS JSON 1.1, SigV4, ARNs), webhooks, Web UI
- `apps/go/flags/server/` - flags-server (OpenFlags): AppConfig + AppConfigData (restJson1), `/openflags/v1` extension API (targeting, evaluation, SDK keys, audit), Web UI
- `apps/go/flags/playground/` - OpenFlags Go SDK example
- `apps/go/iam/server/` - iam-server (OpenIAM): IAM + STS (Query protocol, XML), internal API for the other services (`/openaws/iam/v1/`), Web UI
- `pkgs/v1/common/` - Libraries shared by all services: config, credentials, environment, iampolicy (IAM policy language + evaluator), id, kv, logger
- `pkgs/v1/server/` - Server components shared by all services: health, metrics, middleware (SigV4 auth, rate limiting, request logging), tls, serverbase, ui, admin (credentials API), console (registration), iamauth (OpenIAM enforcement) (see docs/server-components.md, docs/console.md, docs/iam/README.md)
- `apps/go/console/server/` - Optional openaws console (one UI for every registered service, onboarding, access keys)
- `apps/go/cli/` - `openaws` CLI (credentials and onboarding without a UI)
- `pkgs/v1/ssm/` - SSM domain services, agent, agentproto, ssmmessages (kv store and credentials live in `pkgs/v1/common`)
- `pkgs/v1/sqs/` - SQS queue engine (`queue/`, stores, DLQ)
- `pkgs/v1/cloudwatch/` - metric engine on the shared kv store (tiers, sketches), metric math, PromQL, intake converters (`ingest/`)
- `pkgs/v1/tickets/` - OpenTickets engine (workspaces, teams, issues, projects, cycles, webhooks on the shared kv store), `types/`, `dispatcher/`
- `pkgs/v1/iam/` - OpenIAM engine (users, groups, roles, policies, access keys, STS sessions, simulator)
- `pkgs/v1/flags/` - OpenFlags engine (AppConfig resources, deployments, data plane), `eval/` (GrowthBook-compatible evaluation), `schema/` (flag documents), `client/` (Go SDK)
- `apps/go/ecr/server/` - ecr-server (OpenECR): ECR API (AWS JSON 1.1) + OCI Distribution `/v2/` endpoint, Web UI
- `pkgs/v1/ecr/` - OpenECR engine (repositories, images, manifests, policies, lifecycle, pull-through, GC), `blob/` (memory, filesystem, s3 blob stores)
- `apps/go/s3/server/` - s3-server (OpenS3): Amazon S3 REST API (restXml, path + virtual-hosted style, aws-chunked, presigned URLs), Web UI
- `pkgs/v1/s3/` - OpenS3 engine (buckets, versioned objects, multipart uploads, checksums, CORS, policies) with memory/filesystem object data stores
- `tools/` - Custom Bazel rules, release tool, CI helpers
- `deploy/helm/` - `openaws-common` library chart, thin per-service charts (`<svc>/`), `openaws` umbrella chart (see docs/helm.md)
- `examples/<svc>/` - Deployment examples (Docker, Docker Compose, Kubernetes, CLI commands)
- `docs/<svc>/` - Service documentation (see also `docs/<svc>/AGENTS.md`)

## Go Conventions
Use custom `openaws_go_library`, `openaws_go_binary`, `openaws_go_test`, and `openaws_go_image` rules instead of standard go_* rules.
All Go services follow the pattern: main.go in service root with structured configuration using `config.ConfigI[T]` and `env.Environment`.
Import paths follow the `github.com/tguidoux/openaws/` prefix.
Never import one service's packages (`pkgs/v1/<svc>`, `apps/go/<svc>`) from another service; move shared code to `pkgs/v1/common`.
Configuration structs use YAML tags and environment-specific configs.
Services include health check servers on port 8001 for non-local environments.
Use `//visibility:public` for shared libraries, `//visibility:private` for internal packages.

## Service Patterns
Go services: `apps/go/<svc>/server/{main.go,config.go,config.yaml,BUILD.bazel}`.
Binary `<svc>-server`, image target `<svc>_server_image`, published to `ghcr.io/tguidoux/openaws/<svc>-server`.
Every service is registered in `services.yaml`; `bazel run //tools/services:check` enforces the conventions, CI builds each
service in a matrix, and `bazel run //tools/release -- --service <svc>` releases it (tag `<svc>/vX.Y.Z`).
Generate a new service with `bazel run //tools/scaffold -- new <svc> --title "..." --aws "..."` (see
`docs/adding-a-service.md`); never copy a service by hand. It creates the server skeleton, the `pkgs/v1/<svc>` stub,
the Helm chart (with `NOTES.txt`), docs (`README.md`, `configuration.md`, `AGENTS.md`), examples (compose, Kubernetes,
quick-start) and all registry entries, including both compose stacks. Services with an AWS counterpart document
Terraform (`hashicorp/aws`) in a `## Terraform` README section with a runnable `examples/<svc>/terraform/main.tf`.

Every service follows the same pattern (see "The service pattern" in `AGENTS.md`; `tools/services:check` enforces it):
- Config sections: `server`, `<svc>`, `log`, `health`, `ui`, `metrics`, `environment`, `requestLogging`, `rateLimit`,
  `auth`, `openaws`.
- Storage: `<svc>.storageType` = memory | sqlite | badger | postgres via `pkgs/v1/common/kv` and
  `pkgs/v1/common/credentials` (`storage.go`); the domain engine in `pkgs/v1/<svc>` takes a `kv.Store`.
- API chain: `RequestLogger` → SigV4 auth → rate limiter → `console.Setup`; servers on `serverbase`, health on 8001
  outside LOCAL, graceful shutdown.
- OpenIAM: `apps/go/<svc>/server/iam_authorizer.go` (an `iamauth.Mapper`: request → `<svc>:<Action>` + resource
  ARNs/policy/tags) and `iamauth.Setup` in `main.go`, applied to the SigV4 middleware (`openaws.iam.url` enables it).
- UI sign-in: `SetAuth(iamauth.UIAuth(...))` on the UI server in `main.go` (fail closed without it).
- UI tables: wrap each `<table class="table">` in `<div class="table-wrap">`; long values use `cell-wrap`,
  `{{copyCell .Arn}}` (truncate + title + copy) or `cell-clamp` (see docs/server-components.md#long-values).
- List pages: row selection with bulk actions (`form[data-bulk]`, `{{selectCell}}`, `{{bulkBar}}`,
  `ui.ParseBulk`); apply the action to every selected row and report the refused ones
  (see docs/server-components.md#row-selection-and-bulk-actions).
- UI tabs: shared Credentials, Metrics and Terraform pages. The Terraform tab (`sharedui.TerraformRoutes`) shows
  `examples/<svc>/terraform/main.tf`, embedded by `examples/<svc>/terraform/example.go` (`Example: terraform.MainTF`),
  or `Unsupported:` when the service has no `hashicorp/aws` resources. Update the example when resources change.
- LLM docs: `apps/go/<svc>/server/llm.txt` (embedded by `llmdoc.go`), served without sign-in at `/llm.txt` and
  `/llms.txt` by the API (`serverbase.WithLLMDoc` after `console.Setup`) and the UI (`SetLLMDoc`). It names every
  action of `docs/<svc>/api-reference.md` (enforced by `tools/services:check`): update it with every API change.
- The service runs in `apps/docker_compose/openaws` and `examples/openaws/docker-compose.yml`.
When the pattern changes, update every service, the scaffold templates, `tools/services/check.go` and these
instructions in the same change.

## Configuration
Environment-specific configuration in YAML files (config.yaml for local, values.{env}.yaml for deployments).
Secrets are injected with `SECTION__KEY` environment variables (e.g. `SSM__SERVERSECRET`).
Configuration structs embed `config.ConfigI[T]` for automatic loading and validation.
Environment enum: LOCAL, STAGING, PROD using `env.Environment` type.

## Deployment
Use `openaws_go_image` macros for containerization. Server images use distroless; the ssm-agent image is Ubuntu-based.
Registry: `ghcr.io/tguidoux/openaws`. Helm charts live in `deploy/helm/<svc>`. Releases are tagged `<svc>/vX.Y.Z`.

## Testing
Go: Use `openaws_go_test` with testify/assert for assertions.

### Test Folder Structure
All tests should be placed in a `tests/` subfolder within each package:
```
pkgs/v1/mypackage/
├── BUILD.bazel          # Library definitions only
├── mycode.go
└── tests/
    ├── BUILD.bazel      # Test definitions
    └── mycode_test.go   # Go tests
```

## Generating openaws_go_test, openaws_go_library
Run `bazel run //:gazelle` after adding new test files or packages to auto-generate BUILD.bazel entries.

## Development Workflow
`bazel run //:clean` - Complete workspace cleanup.
`bazel run //:gazelle` - Update BUILD files after adding dependencies.
`bazel run //:go.clean` - Go-specific cleanup (gazelle + update repositories).  
`bazel run //:bazel.clean` - Bazel formatting. - Run buildifier on all Bazel files.

Use `//:clean` when starting work after pulling changes or before committing.
Use `//:go.clean` when adding Go dependencies or new Go packages.
Use `//:bazel.clean` when Bazel files need formatting.
Use `//:gazelle` when adding new Go packages or dependencies or creating new Go files.

For Go deps: add to go.mod, run `bazel run //:go.clean`, then buildozer commands as prompted.

### Buildifier / Buildozer
Use `bazel run //:buildifier` if you want to use buildifier directly.
Use `bazel run //:buildozer` if you want to use buildozer directly.

## Security & Best Practices
Never hardcode secrets; inject them through environment overrides or Kubernetes Secrets.
Store tokens and activation codes only as SHA-256 hashes and compare them in constant time.
Use structured logging with context throughout the application.
Implement graceful shutdown handlers in long-running services.
Health checks on /health endpoint for Kubernetes readiness/liveness probes.
Follow principle of least privilege for service accounts and IAM roles.

## Code Quality Principles
Prefer simple, readable code over clever solutions.
Use clear, descriptive variable and function names that explain intent.
Keep functions small and focused on a single responsibility.
Avoid deep nesting - prefer early returns and guard clauses.
Write modular code by breaking down functionality into reusable, self-contained components.
Write code that tells a story - other humans should easily understand the flow.
Group related functionality together in logical packages/modules.
Use consistent naming conventions across the codebase.
Keep dependencies minimal - only import what you actually need.
Separate concerns: business logic, data access, configuration, and presentation.
Make implicit dependencies explicit through clear interfaces.
Handle errors explicitly and provide meaningful error messages.
Use structured error types that can be easily debugged.
Fail fast and fail clearly - don't hide errors or continue with invalid state.
Add context to errors to help with debugging (file paths, user IDs, request IDs).
Log errors with enough detail for troubleshooting but not sensitive data.
Write self-documenting code with clear names and structure.
Add comments for complex business logic or non-obvious decisions.
Document public APIs and their expected behavior.
Use examples in documentation to show intended usage.
Keep README files updated with setup and usage instructions.
Write tests that describe the expected behavior, not just the implementation.
Use descriptive test names that explain what is being tested.
Keep tests simple and focused on one aspect of functionality.
Test the happy path, error cases, and edge conditions.
Make tests independent - they should not rely on each other.
Optimize for readability first, performance second.
Use appropriate data structures for the problem at hand.
Avoid premature optimization - measure before optimizing.
Consider the human cost of complexity when making performance trade-offs.
Document any performance-critical code sections.

Always consider the existing patterns and use the appropriate custom Bazel rules, configuration structures, and architectural patterns established in this monorepo.
