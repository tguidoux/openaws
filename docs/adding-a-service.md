# Adding a New Service

This guide explains how to add a new AWS-compatible service to openaws: first with the
scaffold generator (which creates everything for you), then how to turn the skeleton into a
real service. Every openaws service follows the same conventions, enforced by
`bazel run //tools/services:check`.

## TL;DR

```bash
# 1. Generate everything (server skeleton, domain package, Helm chart, docs, examples,
#    and the registry entries in services.yaml, BUILD.bazel, the umbrella chart,
#    deploy/helm/test.sh and the README services table)
bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "AWS <Service>"

# 2. Generate the BUILD.bazel entries for the new Go packages
bazel run //:gazelle

# 3. Verify
bazel test //apps/go/<name>/... //pkgs/v1/<name>/...
bazel run //tools/services:check
deploy/helm/test.sh

# 4. Implement real actions (see below), then release
bazel run //tools/release -- --service <name>
```

## What the scaffold generates

`bazel run //tools/scaffold -- new <name> --title "OpenXYZ" --aws "..."` creates:

| Path | Content |
|------|---------|
| `apps/go/<name>/server/` | `<name>-server` binary: `main.go`, `config.go`, `config.yaml`, `BUILD.bazel` (`<name>_server_image` + `service_files` filegroup) |
| `apps/go/<name>/server/handlers/` | AWS JSON 1.1 dispatch with a valid `UnknownOperationException` error for unknown actions, health server (port 8001), UI placeholder page, Prometheus metrics server |
| `apps/go/<name>/server/middleware/` | SigV4 auth middleware (same algorithm as ssm/sqs) with tests |
| `pkgs/v1/<name>/` | Domain package stub (`Engine`) with a test |
| `deploy/helm/<name>/` | Thin Helm chart on `openaws-common`: `Chart.yaml`, `values.yaml`, `values.prod.yaml`, `templates/all.yaml` |
| `docs/<name>/` | `README.md`, `configuration.md`, `AGENTS.md` |
| `examples/<name>/` | `README.md` |

It also registers the service in:

- [`services.yaml`](../services.yaml) — name, title, aws description, ports, images
- [`BUILD.bazel`](../BUILD.bazel) — `service_files` filegroup entry
- `deploy/helm/openaws/Chart.yaml` + `values.yaml` — umbrella dependency with `<name>.enabled` condition
- [`deploy/helm/test.sh`](../deploy/helm/test.sh) — `SERVICES` list
- [`README.md`](../README.md) — services table row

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
  sqs 9324-9326 → next service gets 9340-9342).
- **`--dry-run`** prints the full content of every file it would create and every registry
  file it would edit, then writes nothing.
- **`--out <dir>`** runs the generator against a copy of the repository instead of the
  working tree — this is how [`tools/scaffold/e2e.sh`](../tools/scaffold/e2e.sh) tests it.

The generated server is intentionally minimal and template-based, so it is easy to update when
the shared server components land in `pkgs/v1/server`.

## What the generated server already does

- **Config loading** through `pkgs/v1/common/config` (`SECTION__KEY` env overrides,
  validation), same as ssm/sqs.
- **AWS JSON 1.1 wire protocol**: the action comes from the `X-Amz-Target` header
  (`Open<Name>.<Action>`), the response is JSON, errors are
  `{"__type": "<Code>", "message": "..."}`. Unknown actions return
  `UnknownOperationException`.
- **SigV4 authentication** wired exactly like ssm/sqs (verify the signature against a
  credential; disabled by default in the Helm values, enabled in `config.yaml`).
- **Health** on `:8001/health` in non-local environments (Kubernetes probes).
- **Prometheus metrics** on the metrics port (`/metrics`).
- **Web UI placeholder** on the UI port.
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
   between services in `pkgs/v1/common` (see [docs/shared-packages.md](shared-packages.md)).
5. **Add tests** in the `tests/` subfolder of the package (testify, happy path + errors).
6. **Document the actions** in `docs/<name>/README.md` (or an `api-reference.md` like
   [docs/sqs/api-reference.md](sqs/api-reference.md)) and update `docs/<name>/AGENTS.md`.
7. **Regenerate BUILD files** with `bazel run //:gazelle` after adding Go files, and run
   `bazel run //:bazel.clean` to format the Bazel files.

## Releasing

Each service is released on its own with the release tool (see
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
- **End-to-end**: `tools/scaffold/e2e.sh` (or `bazel run //tools/scaffold:e2e`) copies the
  repository to a temporary worktree, scaffolds a `dummy` service, then runs
  `go build ./...`, `go vet ./...`, the service tests, `bazel run //tools/services:check`,
  `deploy/helm/test.sh`, `bazel run //:gazelle -- update -mode=diff` and boots the server to
  curl health/metrics/UI/API. Set `SKIP_BAZEL=1` to skip the Bazel steps.
