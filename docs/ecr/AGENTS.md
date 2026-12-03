# ecr service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenECR. This service was generated
with `bazel run //tools/scaffold`; read [docs/adding-a-service.md](../adding-a-service.md) for
the conventions every openaws service follows.

## Golden Rules

1. **Search before writing.** Look at how the other services (tickets and flags are the newest reference) solve
   the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the
   AWS API reference for EC2 Container Registry (Docker/OCI image registry).
6. **Keep the service pattern.** Do not remove or rename shared config sections (`requestLogging`, `rateLimit`,
   `auth`, `openaws`, storage backends), chart files (`NOTES.txt`) or examples: `bazel run //tools/services:check`
   enforces them (see "The service pattern" in the root [AGENTS.md](../../AGENTS.md)).

## Project Layout

```
apps/go/ecr/
└── server/                 # ecr-server binary
    ├── main.go             # Entry point — startup, wiring, background GC + lifecycle, shutdown
    ├── config.go           # ServerConfig struct (config.ConfigI[T])
    ├── config.yaml         # Local dev configuration
    ├── auth_middleware.go  # Shared SigV4 middleware wired with AWS JSON 1.1 errors (/v2/ exempt)
    ├── iam_authorizer.go   # OpenIAM resource mapper (ecr:<Action> on repository ARNs)
    ├── registry_auth.go    # /v2/ caller resolution (credential store or OpenIAM) + per-request authorization
    ├── storage.go          # kv + credential + blob stores (memory/sqlite/badger/postgres; memory/filesystem/s3 blobs)
    ├── startup_repositories.go  # repositories seeded from config at startup
    ├── handlers/           # AWS JSON 1.1 dispatch + OCI Distribution /v2/ + registry tokens
    │   ├── registry_authz.go  # /v2/ request -> ECR actions (RegistryAuthenticator hook)
    │   └── tests/          # Handler tests
    ├── integration/        # aws-sdk-go-v2/service/ecr tests behind the real SigV4 middleware
    └── ui/                 # Web UI pages on the shared UI base (credentials + metrics included)
pkgs/v1/ecr/
├── engine.go               # Domain engine on the shared kv.Store
├── repositories.go         # Repository CRUD, tags, pagination
├── images.go               # Manifests, tags, immutability, scans, batch operations
├── uploads.go              # Upload sessions (chunked parts on disk, assembled on completion)
├── policies.go             # Repository + registry policies, scanning, replication
├── lifecycle.go            # Lifecycle policies, preview, background evaluator
├── pullthrough.go          # Pull-through rules + upstream registry client
├── registry.go             # (blob helpers used by the /v2/ endpoint)
├── gc.go                   # Blob mark-and-sweep GC, stale upload expiry
├── token.go                # HMAC-signed ECR authorization tokens
├── time.go                 # epoch-seconds wire timestamps
├── blob/                   # Blob store: memory, filesystem, s3 (+ conformance tests)
└── tests/
deploy/helm/ecr/      # Thin Helm chart on openaws-common (all.yaml, NOTES.txt, values, values.prod)
docs/ecr/             # This documentation
examples/ecr/         # Compose, Kubernetes and quick-start examples
```

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/ecr/server:ecr-server` |
| Run tests | `bazel test //apps/go/ecr/... //pkgs/v1/ecr/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service ecr` |

## Implementing Actions

1. Register the action in `apps/go/ecr/server/handlers/actions_*.go` with `register(...)`.
2. Implement the domain logic in `pkgs/v1/ecr` (never in the server package).
3. Match the AWS ECR API reference: action names, member names and error codes must be identical
   (timestamps are epoch seconds; tags are `[{Key, Value}]` lists on the wire).
4. Add a test in `handlers/tests` for each action (happy path, error cases, edge conditions) and
   an SDK-level test in `integration/` for new flows.
5. Document the action in `docs/ecr/api-reference.md` and extend `examples/ecr/commands/quick-start.sh`.
6. Add the change to `CHANGELOG.md`.

## Service-specific notes

- **Two wire protocols**: the AWS JSON 1.1 API (`POST /`, `X-Amz-Target:
  AmazonEC2ContainerRegistry_V20150921.<Action>`) and the OCI Distribution API (`/v2/`). The
  `/v2/` prefix is exempt from SigV4 (see `auth_middleware.go`) and authenticated by the ECR
  authorization token inside the handlers. The token is bound to the caller's access key (the auth
  middleware sets `WithCredential`); every `/v2/` request re-resolves that key
  (`handlers.Options.RegistryAuth`, implemented in `registry_auth.go`) and authorizes the matching
  ECR action on the repository (`registryChecks` in `handlers/registry_authz.go`). A new `/v2/` route
  must add its actions there; never serve a registry route without an authorization check.
- **Blobs are not in the kv store**: image layers and configs live in the pluggable
  `pkgs/v1/ecr/blob` store (memory, filesystem, S3). Only metadata (repositories, images, tags,
  policies, upload sessions) is in the kv store.
- **Repository names contain slashes** (`team/app`), so the UI routes and the `/v2/` paths are
  dispatched manually from wildcard patterns instead of ServeMux segments.
- **Uploads stream to disk**: chunked upload parts land in the OS temp dir and are assembled
  into the blob store on completion; the digest is verified there. Never buffer a layer in
  memory.

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/ecr/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/ecr/terraform/main.tf](../../examples/ecr/terraform/main.tf), embedded by
`examples/ecr/terraform/example.go`, so the tab always shows the tested example. **When OpenECR's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.

## LLM documentation (`llm.txt`)

[`apps/go/ecr/server/llm.txt`](../../apps/go/ecr/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.
