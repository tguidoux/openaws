# codedeploy service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenCodeDeploy, the AWS CodeDeploy-compatible
deployment service.

## Golden Rules

1. **Search before writing.** Look at how the other services (tickets and flags are the newest reference) solve
   the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies (`bazel test //...`).
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the
   AWS API reference for AWS CodeDeploy.
6. **Keep the service pattern.** Do not remove or rename shared config sections (`requestLogging`, `rateLimit`,
   `auth`, `openaws`, storage backends), chart files (`NOTES.txt`) or examples: `bazel run //tools/services:check`
   enforces them (see "The service pattern" in the root [AGENTS.md](../../AGENTS.md)).

## Project Layout

```
apps/go/codedeploy/
└── server/                 # codedeploy-server binary
    ├── main.go             # Entry point — startup, wiring, deployment ticker, graceful shutdown
    ├── config.go           # ServerConfig struct (config.ConfigI[T])
    ├── config.yaml         # Local dev configuration
    ├── auth_middleware.go  # Shared SigV4 middleware wired with protocol-aware errors (JSON 1.1 / RPCv2 CBOR)
    ├── iam_authorizer.go   # OpenIAM mapper: codedeploy:<Action> + application/group/config ARNs
    ├── storage.go          # Shared kv + credential stores (memory/sqlite/badger/postgres)
    ├── handlers/           # Action dispatch (handlers.go + actions.go), AWS JSON 1.1 + RPCv2 CBOR (protocol.go)
    │   └── tests/          # Handler wire tests
    └── ui/                 # Web UI: applications, groups, deployments, configs pages
        └── tests/
pkgs/v1/codedeploy/
├── engine.go               # Applications, ARNs, predefined deployment configs
├── groups.go              # Deployment groups, configs, instances, tags
├── deployments.go          # Deployments, lifecycle events, revisions, Tick
├── models.go               # Wire models (epoch timestamps)
├── errors.go               # CodeDeploy error codes
└── tests/
deploy/helm/codedeploy/      # Thin Helm chart on openaws-common
docs/codedeploy/             # This documentation
examples/codedeploy/         # Compose, Kubernetes and quick-start examples
```

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/codedeploy/server:codedeploy-server` |
| Run tests | `bazel test //apps/go/codedeploy/... //pkgs/v1/codedeploy/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service codedeploy` |

## Domain model

- **Application** (`codedeploy.apps`): a name grouping deployment groups. ARN
  `arn:aws:codedeploy:{region}:{account}:application:{name}`.
- **DeploymentGroup** (`codedeploy.groups`): instance tag filters + a deployment configuration.
  ARN `…:application:{app}:deploymentgroup:{group}`.
- **DeploymentConfig** (`codedeploy.configs`): minimum healthy hosts (HOST_COUNT or
  FLEET_PERCENT). The `CodeDeployDefault.*` built-ins are installed at startup and cannot be
  deleted.
- **Deployment** (`codedeploy.deployments`): a deployment record plus per-instance
  `InstanceSummary` state with the full lifecycle event list. The engine's `Tick` (driven by
  `codedeploy.deploymentTickSeconds`) completes one event per instance per tick, starts the next
  batch respecting minimum healthy hosts, and finishes the deployment when every instance is
  terminal. Groups tagged `openaws:lifecycle=external` are never simulated: events advance only
  through `PutLifecycleEvent` and `Tick` fails those running past `openaws:hook-timeout-seconds`.
  A group `deploymentReadyOption` of `STOP_DEPLOYMENT` creates deployments in `Ready` until
  `ContinueDeployment`; `Tick` stops them after `waitTimeInMinutes` (`ReadyUntil`).
  `DeploymentInput.AutoApprove` skips `Ready` (the server's `iam_authorizer.go` also requires
  `codedeploy:ContinueDeployment` for it); deployments record `CreatedBy`, `ApprovalMode`
  (`manual` | `auto-deployment` | `auto-group`) and `ApprovedBy`.
  `ListDeploymentsAwaitingApproval` reads the active-deployment index (UI "Waiting for approval").
  UI actions taken for the signed-in principal (approve, reject, auto-approve) are authorized with
  `iamauth.Enforcement.AuthorizeUI`. `failDeployment` starts the
  auto-rollback deployment (last successful revision) when `autoRollbackConfiguration` asks for it.
- **Instance** (`codedeploy.instances`): registered instances matched by group tag filters; a
  group with no match deploys to a single simulated instance.
- **Revision** (`codedeploy.revisions`): S3 / GitHub / String / AppSpecContent locations keyed
  by their location JSON.

## Adding an action

1. Add the domain method in `pkgs/v1/codedeploy` (never in the server package).
2. Register it in the `actions` map in `apps/go/codedeploy/server/handlers/handlers.go` and
   implement the wire mapping in `actions.go`.
3. Match the AWS API reference: action names, member names and error codes must be identical.
4. Add a test in `pkgs/v1/codedeploy/tests` (domain) and `handlers/tests` (wire).
5. Document it in `docs/codedeploy/api-reference.md`, extend
   `examples/codedeploy/commands/quick-start.sh`, and add a `CHANGELOG.md` entry.

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/codedeploy/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/codedeploy/terraform/main.tf](../../examples/codedeploy/terraform/main.tf), embedded by
`examples/codedeploy/terraform/example.go`, so the tab always shows the tested example. **When OpenCodeDeploy's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.

## LLM documentation (`llm.txt`)

[`apps/go/codedeploy/server/llm.txt`](../../apps/go/codedeploy/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.
