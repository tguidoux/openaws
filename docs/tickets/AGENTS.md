# tickets service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

OpenTickets is a Linear-style issue tracker with an AWS-style API (AWS JSON 1.1, SigV4, ARNs,
`NextToken` pagination, `ClientToken` idempotency, tags, EventBridge-shaped webhook events).
There is no AWS service to mirror, so **the API reference in [api-reference.md](api-reference.md)
is the contract**: keep it in sync with the engine types.

## Golden Rules

1. **Search before writing.** Follow the patterns of ssm and sqs (config, storage, handlers, UI).
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common` or
   `pkgs/v1/server`. Never import `pkgs/v1/ssm` or `pkgs/v1/sqs` from tickets (and vice versa).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS conventions.** PascalCase members, AWS error codes (`ValidationException`,
   `ResourceNotFoundException`, `ConflictException`, ...), `MaxResults`/`NextToken`, `ClientToken`,
   ARNs, epoch-second timestamps. New actions use `<Verb><Resource>` names.
6. **One transaction per action.** Mutations, activity (`recordEvent`) and webhook events (`emit`)
   are written in the same `Engine.update` transaction.

## Project Layout

```
apps/go/tickets/server/        # tickets-server binary
├── main.go                    # wiring: storage, engine, dispatcher, middleware, servers
├── config.go / config.yaml    # ServerConfig (tickets, events, auth, rateLimit, ...)
├── storage.go                 # kv + credential stores (memory/sqlite/badger/postgres)
├── auth_middleware.go         # shared SigV4 middleware → types.Caller in the context
├── startup_workspaces.go      # tickets.startup seeding
├── handlers/                  # AWS JSON 1.1 dispatch (actions.go registers every action)
├── integration/               # end-to-end test with SigV4-signed requests
└── ui/                        # Linear-style web app (templates/, assets/, handler*.go)
pkgs/v1/tickets/
├── types/                     # errors, ARNs, timestamps, pagination, caller
├── engine.go store.go         # engine, transactions, buckets, indexes, unique constraints
├── model.go validate.go       # resource types and constants, validation
├── <aggregate>.go             # one file per aggregate with its inputs/outputs and actions
├── events.go webhooks.go      # outbox + webhook CRUD
├── dispatcher/                # webhook delivery (HMAC, retries, SSRF guard)
└── tests/                     # engine tests (testify, memory kv)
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

## Adding an action

1. Add the `<Action>Input` / output types and the `Engine` method in the aggregate's file in
   `pkgs/v1/tickets`. Validate input, check permissions (`requireAdmin` / `requireWriter`), mutate
   inside `e.update`, maintain indexes (`idxPut`/`idxDelete`) and unique keys (`uniqClaim`/`uniqRelease`),
   then `w.emit(...)` the event.
2. Register it in `apps/go/tickets/server/handlers/actions.go` (`register` or `registerNoOutput`)
   and update the count in `handlers/tests`.
3. Add engine tests in `pkgs/v1/tickets/tests` (happy path, errors, edge cases).
4. Document it in [api-reference.md](api-reference.md) (and [events.md](events.md) for new events).
5. If the UI needs it, add a route in `ui/handler.go` and a template in `ui/templates`.

## Adding a field to an issue

Add it to `Issue` (model.go), `CreateIssueInput`/`UpdateIssueInput` and `applyIssueUpdateRec`
(with a `note(...)` so it shows in the activity history), index it in `issueIndexes` if it is
filterable, add the filter to `IssueFilter`/`matchIssue`, then show it in `ui/templates`.

## Terraform

OpenTickets has no AWS counterpart, so the `hashicorp/aws` provider has no resources for it: the web UI's
**Terraform** tab (`sharedui.TerraformRoutes` with `Unsupported:` in `apps/go/tickets/server/ui/server.go`) says so.
If a Terraform integration is added later, add a runnable `examples/tickets/terraform/main.tf` with an `example.go`
that embeds it and pass `Example: terraform.MainTF` instead (update the example and the tab when resources change);
`bazel run //tools/services:check` enforces the tab.

## LLM documentation (`llm.txt`)

[`apps/go/tickets/server/llm.txt`](../../apps/go/tickets/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.
