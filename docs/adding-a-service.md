# Adding a New Service

This guide explains how to add a new AWS-compatible service to openaws: first with the
scaffold generator (which creates everything for you), then how to turn the skeleton into a
real service. Every openaws service follows the same conventions, enforced by
`bazel run //tools/services:check`.

## TL;DR

```bash
# 1. Generate everything (server skeleton, domain package, Helm chart, docs, examples,
#    and the registry entries in services.yaml, BUILD.bazel, the umbrella chart,
#    deploy/helm/test.sh, the README services table and both compose stacks)
bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "AWS <Service>"

# 2. Verify (the generated BUILD.bazel files are already gazelle-clean)
bazel test //apps/go/<name>/... //pkgs/v1/<name>/...
bazel run //tools/services:check
deploy/helm/test.sh

# 3. Implement real actions (see below), then release
bazel run //tools/release -- --service <name>
```

## What the scaffold generates

`bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "..."` creates:

| Path | Content |
|------|---------|
| `apps/go/<name>/server/` | `<name>-server` binary: `main.go`, `config.go`, `config.yaml`, `auth_middleware.go`, `iam_authorizer.go` (OpenIAM resource mapper), `llm.txt` + `llmdoc.go` (LLM-oriented API docs served at `/llm.txt`), `storage.go` (shared kv + credential stores: memory, SQLite, Badger, Postgres), `BUILD.bazel` (`<name>_server_image` + `service_files` filegroup) |
| `apps/go/<name>/server/handlers/` | AWS JSON 1.1 dispatch, with a valid `UnknownOperationException` error for unknown actions, plus tests |
| `apps/go/<name>/server/ui/` | Web UI on the shared UI base: home page, plus the shared Credentials, Metrics and Terraform tabs, with tests |
| `pkgs/v1/<name>/` | Domain package stub (`New(store kv.Store, opts Options) *Engine`) with a test |
| `deploy/helm/<name>/` | Thin Helm chart on `openaws-common`: `Chart.yaml`, `values.yaml`, `values.prod.yaml` (sqlite + persistence), `templates/all.yaml`, `templates/NOTES.txt` |
| `docs/<name>/` | `README.md`, `configuration.md`, `AGENTS.md` |
| `examples/<name>/` | `README.md`, `docker-compose/docker-compose.yml`, `kubernetes/k8s.yaml`, `commands/quick-start.sh` |

It also registers the service in:

- [`services.yaml`](../services.yaml) — name, title, aws description, ports, images
- [`BUILD.bazel`](../BUILD.bazel) — `service_files` filegroup entry
- `deploy/helm/openaws/Chart.yaml` + `values.yaml` — umbrella dependency with `<name>.enabled` condition
- [`deploy/helm/test.sh`](../deploy/helm/test.sh) — `SERVICES` list
- [`README.md`](../README.md) — services table row
- `apps/docker_compose/openaws/` — image in `BUILD.bazel` and service in `docker-compose.yml` (local stack from source)
- [`examples/openaws/docker-compose.yml`](../examples/openaws/docker-compose.yml) — service on the released image

Both compose services register with the console (shared `x-openaws` environment).

## The service pattern

Every service has the same shape, and `bazel run //tools/services:check` fails when one does not:

- **Files**: the server files above, the chart's `templates/all.yaml` and `templates/NOTES.txt`, `docs/<name>/README.md`,
  `configuration.md` and `AGENTS.md`, `examples/<name>/README.md`.
- **Config sections** (in `config.yaml` and the chart's `config:` values): `server`, `<name>` with `storageType`,
  `log`, `health`, `ui`, `metrics`, `environment`, `requestLogging`, `rateLimit`, `auth`.
- **OpenIAM**: `apps/go/<name>/server/iam_authorizer.go` (a `iamauth.Mapper`) and `iamauth.Setup(...)` in `main.go`,
  so the service enforces IAM policies when `openaws.iam.url` is set.
- **UI sign-in**: `SetAuth(iamauth.UIAuth(...))` on the UI server in `main.go`; a UI without it denies every request
  (see [server-components.md](server-components.md#ui-sign-in)).
- **Terraform tab**: the UI serves `sharedui.TerraformRoutes`. With an `examples/<name>/terraform/main.tf`, the
  example has an `example.go` that embeds it and the tab shows it (`Example: terraform.MainTF`); without one, the
  tab sets `Unsupported:` to explain why.
- **LLM documentation**: `apps/go/<name>/server/llm.txt`, embedded by `llmdoc.go` and served without sign-in at
  `/llm.txt` (alias `/llms.txt`) on the API (`serverbase.WithLLMDoc`) and the UI (`SetLLMDoc`). It explains the
  endpoint, SigV4, the protocol, every action with its key parameters, examples and doc links. The check fails when
  an action of `docs/<name>/api-reference.md` is not named in it, so update it whenever the API changes.
- **Stacks**: the service runs in both compose stacks and the umbrella chart.
- Ports and image names match `services.yaml`.

When the pattern changes, change it in every service, the scaffold templates (`tools/scaffold/templates`) and
`tools/services/check.go` in the same PR, and update [AGENTS.md](../AGENTS.md) and
[.github/copilot-instructions.md](../.github/copilot-instructions.md).

### Command reference

```
bazel run //tools/scaffold -- new <name> [flags]

  --title string    human title of the service (e.g. "OpenSQS") [required]
  --aws string      AWS service it is compatible with [required]
  --ports api,ui,metrics
                    comma-separated ports (default: next free triple from services.yaml)
  --dry-run         print every file it would create instead of writing them
  --out dir         generate into a copy of the repository rooted at dir (for testing)
```

Behavior notes:

- **Idempotent-safe.** It refuses to run when the service already exists in `services.yaml`
  or when any of its directories (`apps/go/<name>`, `pkgs/v1/<name>`, ...) already exists.
- **Port selection.** When `--ports` is omitted, the next free `api/ui/metrics` triple is
  derived from `services.yaml` (blocks of three, ten above the current maximum: ssm 9330-9332,
  sqs 9324-9326, cloudwatch 9340-9342 → next service gets 9350-9352).
- **`--dry-run`** prints the full content of every file it would create and every registry
  file it would edit, then writes nothing.
- **`--out <dir>`** runs the generator against a copy of the repository instead of the
  working tree — this is how [`tools/scaffold/e2e.sh`](../tools/scaffold/e2e.sh) tests it.

The generated server contains no plumbing of its own. Health, metrics, TLS, the SigV4 middleware,
request logging and the UI base come from the shared components in `pkgs/v1/server` (see
[server-components.md](server-components.md)), and credentials come from `pkgs/v1/common/credentials`.
The output is gofmt'd, and its `BUILD.bazel` dependency lists are sorted the way gazelle writes them.

## What the generated server already does

- **Config loading** through `pkgs/v1/common/config` (`SECTION__KEY` env overrides,
  validation), same as ssm/sqs.
- **AWS JSON 1.1 wire protocol**: the action comes from the `X-Amz-Target` header
  (`Open<Name>.<Action>`), the response is JSON, errors are
  `{"__type": "<Code>", "message": "..."}`. Unknown actions return
  `UnknownOperationException`.
- **SigV4 authentication** with the shared middleware (`pkgs/v1/server/middleware`), enabled by
  default. It checks signatures against the shared credential store (memory, SQLite, Badger or Postgres). Create access
  keys in the web UI (`/credentials`) or seed them with `auth.initialCredentials`.
- **Health** on `:8001/health` in non-local environments (Kubernetes probes).
- **Prometheus metrics** on the metrics port (`/metrics`), plus an `open<name>_api_requests_total` counter.
- **Web UI** on the UI port: home page, Credentials, Metrics and Terraform tabs, with the same look as ssm/sqs.
- **openaws console integration** (optional): `console.Setup` adds the admin API (`/openaws/admin/v1/`, manage
  credentials with the `openaws` CLI) and registers the service with the console when `openaws.token` and
  `openaws.console.url` are set. With the Helm umbrella chart, the new service shows up in the console as soon as it
  is enabled. See [console.md](console.md).
- **OpenIAM enforcement** (optional): with `openaws.iam.url` set, access keys are authenticated by
  [OpenIAM](iam/README.md) and every request is authorized as `<name>:<Action>`. The generated
  `iam_authorizer.go` authorizes on `*`; return resource ARNs from it once your service has resources.
- **Storage** on the shared kv store (`<name>.storageType`: memory, sqlite, badger, postgres); the domain
  engine receives the `kv.Store`, and credentials live in the same database.
- **Request logging and rate limiting** (`requestLogging`, `rateLimit`, global or per action).
- **Graceful shutdown** on SIGINT/SIGTERM.

## Implementing real actions

1. **Pick the wire protocol.** The scaffold uses AWS JSON 1.1 (`X-Amz-Target`), which fits
   most modern AWS services. If your service uses the Query protocol (XML, like SQS), look at
   `apps/go/sqs/server/protocol/` and adapt.
2. **Add actions to the dispatch map** in `apps/go/<name>/server/handlers/handlers.go`:

   ```go
   var actions = map[string]actionFunc{
       "ListThings": func(ctx context.Context, body json.RawMessage) (any, *APIError) {
           var in ListThingsInput
           if err := json.Unmarshal(body, &in); err != nil {
               return nil, &APIError{Code: "SerializationException", Message: err.Error(), Status: http.StatusBadRequest}
           }
           out, err := engine.ListThings(ctx, &in) // domain logic in pkgs/v1/<name>
           ...
       },
   }
   ```

3. **Keep AWS wire compatibility.** Action names, member names and error codes must match
   the AWS API reference for your service. Error codes are PascalCase (`ValidationError`,
   `ResourceNotFoundException`, ...).
4. **Put the domain logic in `pkgs/v1/<name>`** — never in the server package. Share code
   between services in `pkgs/v1/common` (see [docs/shared-packages.md](shared-packages.md)) and
   `pkgs/v1/server` (see [docs/server-components.md](server-components.md)).
5. **Add tests** in the `tests/` subfolder of the package (testify, happy path + errors).
6. **Document the actions** in `docs/<name>/README.md` (or an `api-reference.md` like
   [docs/sqs/api-reference.md](sqs/api-reference.md)) and update `docs/<name>/AGENTS.md`. Name every action with
   its key parameters in `apps/go/<name>/server/llm.txt` (served at `/llm.txt`; the check enforces it).
7. **Regenerate BUILD files** with `bazel run //:gazelle` after adding Go files, and run
   `bazel run //:bazel.clean` to format the Bazel files.
8. **Add UI pages** in `apps/go/<name>/server/ui`: add a template, a route and a `NavLink`.
9. **Describe resources for OpenIAM** in `apps/go/<name>/server/iam_authorizer.go`: return the ARNs
   (`arn:aws:<name>:<region>:<account>:<type>/<id>`), resource policy and tags each action touches, add a
   test, list them in [docs/iam/api-reference.md](iam/api-reference.md#service-actions-and-resources), and
   add `<Title>FullAccess` / `ReadOnlyAccess` managed policies in `pkgs/v1/iam/policies.go`.
10. **Document Terraform** when the service has an AWS counterpart: fill the `## Terraform` section of
    `docs/<name>/README.md` (provider `endpoints` key, example, supported `hashicorp/aws` resources), add a
    runnable `examples/<name>/terraform/main.tf` with an `example.go` that embeds it (copy another service's), show
    it in the UI's Terraform tab (replace `Unsupported:` with `Example: terraform.MainTF` in
    `apps/go/<name>/server/ui/server.go`), and list the resources in [docs/terraform.md](terraform.md).
    Check it with `terraform apply`, a clean `terraform plan` and `terraform destroy` on provider v5 and v6.
    Keep the example up to date when resources change: the Terraform tab shows it as is.

## Releasing

A registered service is part of every platform release: the **Release all** workflow
(`bazel run //tools/release -- --all vX.Y.Z`) tags, builds and publishes everything in `services.yaml`.
A service can also be released on its own with the release tool (see
[CONTRIBUTING.md](../CONTRIBUTING.md#releasing)):

```bash
# Preview
bazel run //tools/release -- --service <name> --dry-run

# Tag <name>/vX.Y.Z, build and push ghcr.io/tguidoux/openaws/<name>-server, GitHub Release
bazel run //tools/release -- --service <name>
```

CI builds every registered service in a matrix (`bazel run //tools/services:check -- matrix`),
so a service that is registered but broken fails CI — that is the point of the registry.

## Testing the scaffold itself

- **Unit tests**: `bazel test //tools/scaffold/...` (template rendering, port selection,
  registry edits, idempotence).
- **End-to-end**: `tools/scaffold/e2e.sh` copies the repository to a temporary worktree, scaffolds a
  `dummy` service, then runs `go build ./...`, `go vet ./...`, the service tests,
  `bazel run //tools/services:check`, `deploy/helm/test.sh`,
  `bazel run //:gazelle -- update -mode=diff`, `bazel test` and `bazel build` (binary and image) on the
  new service. It then starts the server with the config rendered by its Helm chart and checks health,
  metrics, the UI pages, that an unsigned request gets an auth error, and that a SigV4-signed request
  (curl `--aws-sigv4`) reaches the handler. CI runs it as the **Scaffold E2E** job. Set `SKIP_BAZEL=1`
  to skip the Bazel steps, or set `BAZEL_FLAGS` to override the Bazel resource limits.
