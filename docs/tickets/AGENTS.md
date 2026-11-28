# tickets service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenTickets. This service was generated
with `bazel run //tools/scaffold`; read [docs/adding-a-service.md](../adding-a-service.md) for
the conventions every openaws service follows.

## Golden Rules

1. **Search before writing.** Look at how ssm or sqs solve the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the
   AWS API reference for Linear-style issue tracking (workspaces, teams, issues, projects, cycles) with an AWS-style API.

## Project Layout

```
apps/go/tickets/
└── server/                 # tickets-server binary
    ├── main.go             # Entry point — startup, wiring, graceful shutdown
    ├── config.go           # ServerConfig struct (config.ConfigI[T])
    ├── config.yaml         # Local dev configuration
    ├── auth_middleware.go  # Shared SigV4 middleware wired with AWS JSON 1.1 errors
    ├── storage.go          # Credential store (memory/sqlite) + initialCredentials seeding
    ├── handlers/           # AWS JSON 1.1 action dispatch
    │   └── tests/          # Handler tests
    └── ui/                 # Web UI pages on the shared UI base (credentials + metrics included)
pkgs/v1/tickets/
├── engine.go               # Domain engine (placeholder — implement here)
└── tests/
deploy/helm/tickets/      # Thin Helm chart on openaws-common
docs/tickets/             # This documentation
examples/tickets/         # Deployment examples
```

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/tickets/server:tickets-server` |
| Run tests | `bazel test //apps/go/tickets/... //pkgs/v1/tickets/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service tickets` |

## Implementing Real Actions

1. Add the action to the `actions` map in `apps/go/tickets/server/handlers/handlers.go`.
2. Implement the domain logic in `pkgs/v1/tickets` (never in the server package).
3. Match the AWS API reference: action names, member names and error codes must be identical.
4. Add a test in `handlers/tests` for each action (happy path, error cases, edge conditions).
5. Document the action in `docs/tickets/README.md` or an `api-reference.md`.
