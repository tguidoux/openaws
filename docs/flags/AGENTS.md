# flags service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

OpenFlags is a feature flag service compatible with AWS AppConfig and AppConfigData, with GrowthBook-style
targeting, rollouts and experiments stored in an `_openflags` block of the AppConfig flag document.

## Golden Rules

1. **Search before writing.** Look at how ssm or sqs solve the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Paths, headers, member names, timestamps (ISO 8601) and error codes
   must match the AppConfig / AppConfigData models (botocore `service-2.json`). The integration tests use
   the real `aws-sdk-go-v2` clients: run them after any wire change.
6. **Keep evaluation GrowthBook-compatible.** `pkgs/v1/flags/eval` is tested against the GrowthBook SDK
   spec suite (`eval/tests/testdata/cases.json`); never change hashing or operator semantics.
7. **Every edit is a version.** UI and extension endpoints go through `Engine.EditFlags`/
   `CreateHostedConfigurationVersion`; clients only see changes after a deployment.

## Project Layout

```
apps/go/flags/
├── server/                    # flags-server binary
│   ├── main.go                # wiring: storage, engine, deployment ticker, servers, console.Setup
│   ├── config.go, config.yaml # ServerConfig (flags:, startup:)
│   ├── auth_middleware.go     # shared SigV4 middleware: "appconfig" scope, EscapedPathSigning, SDK-key exemptions
│   ├── storage.go             # kv + credential stores (memory/sqlite/badger/postgres)
│   ├── startup_flags.go       # startup.applications seeding
│   ├── handlers/              # restJson1 router
│   │   ├── handlers.go        # Handler, errors (X-Amzn-ErrorType), helpers
│   │   ├── appconfig.go       # AppConfig control plane
│   │   ├── appconfigdata.go   # StartConfigurationSession / GetLatestConfiguration
│   │   ├── extensions.go      # /openflags/v1 (flags, toggle, publish, evaluate, SDK keys, audit, SDK payload)
│   │   └── metrics.go         # openflags_* Prometheus metrics
│   ├── integration/           # aws-sdk-go-v2 appconfig/appconfigdata end-to-end tests
│   └── ui/                    # web UI (server.go routes, handlers.go, flags.go flag editor, templates/)
└── playground/sdk_example/    # Go SDK example
pkgs/v1/flags/
├── engine.go, models.go, errors.go   # Engine, AppConfig models (Time = ISO 8601), error codes
├── resources.go               # applications, environments, profiles, tags, ID/name resolution
├── versions.go                # hosted versions, validation, ValidateConfiguration
├── deployments.go             # strategies, deployments, Tick, Stop/Revert, client splitting
├── dataplane.go               # AppConfigData signed tokens, GetConfiguration
├── flagops.go                 # EditFlags, PutFlag, SetFlagEnabled, Publish, DiffVersions
├── evaluate.go                # Evaluate, SDK payloads, SDK keys (hashed)
├── audit.go                   # audit log
├── eval/                      # pure GrowthBook-compatible engine (conditions, hashing, rules, experiments)
├── schema/                    # flag document format, validation, Compile, JSON schema, diffs
└── client/                    # Go SDK (local evaluation, ETag polling)
deploy/helm/flags/             # thin Helm chart on openaws-common
docs/flags/                    # this documentation
examples/flags/                # CLI, compose, Kubernetes examples
```

## Common Tasks

| Task | Command / place |
|------|-----------------|
| Run the server | `bazel run //apps/go/flags/server:flags-server` |
| Run tests | `bazel test //apps/go/flags/... //pkgs/v1/flags/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Add an AppConfig operation | route in `handlers/appconfig.go` (path/headers from the botocore model), logic in `pkgs/v1/flags`, test in `integration/` with the AWS SDK |
| Add a condition operator / rule option | `eval/` (+ conformance), `schema/` (validation + `compileRule`), UI rule form in `ui/flags.go` |
| Add a UI page | template in `ui/templates/` (includes `flagstyles`), route in `ui/server.go`, handler in `ui/handlers.go` |
| Change configuration | `config.go`, `config.yaml`, `deploy/helm/flags/values.yaml`, `docs/flags/configuration.md` |

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/flags/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/flags/terraform/main.tf](../../examples/flags/terraform/main.tf), embedded by
`examples/flags/terraform/example.go`, so the tab always shows the tested example. **When OpenFlags's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.

## LLM documentation (`llm.txt`)

[`apps/go/flags/server/llm.txt`](../../apps/go/flags/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.
