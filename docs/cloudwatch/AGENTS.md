# cloudwatch service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenCloudWatch. This service was generated
with `bazel run //tools/scaffold`; read [docs/adding-a-service.md](../adding-a-service.md) for
the conventions every openaws service follows.

## Golden Rules

1. **Search before writing.** Look at how ssm or sqs solve the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the
   CloudWatch API reference (2010-08-01); intake payloads must match what real Datadog agents, OTel SDKs/Collectors, Prometheus and StatsD clients send.

## Project Layout

```
apps/go/cloudwatch/server/      # cloudwatch-server binary
├── main.go                     # Startup: storage, engine, compaction + alarm evaluation loops, listeners, graceful shutdown
├── config.go / config.yaml     # ServerConfig (cloudwatch, retention, intake, prometheus sections)
├── router.go                   # API port routing: CloudWatch (SigV4) vs intakes / Prometheus API (API keys)
├── auth_middleware.go          # Shared SigV4 middleware, signing name "monitoring", account in context
├── storage.go                  # kv + credential store (memory/sqlite/badger/postgres), initialCredentials
├── protocol/                   # CloudWatch wire protocols: Query/XML, JSON 1.0, RPCv2 CBOR, errors
├── handlers/                   # Metric actions (actions_put/get.go), alarms + tags (actions_alarms.go), dashboards (actions_dashboards.go)
├── intake/                     # Datadog, OTLP/HTTP, remote_write routes + API-key Authenticator + Sink
├── otlpgrpc/                   # OTLP/gRPC MetricsService listener
├── statsdudp/                  # DogStatsD UDP listener + flush loop
├── promapi/                    # Prometheus HTTP API (engine -> promql.Storage adapter)
├── metrics/                    # opencloudwatch_* Prometheus collectors
└── ui/                         # Namespaces, metric chart, dashboards (dashboards.go + templates/dashboard.{html,js,css}), alarms, intake setup;
                                #   dimensions.go renders dimensions as filter chips (dimChips template)
pkgs/v1/cloudwatch/             # Domain: Engine (Put/Query/Samples/List/GetMetricData/Compact) on pkgs/v1/common/kv
├── alarms.go                   # Metric alarms: validation, CRUD, tags, history (cw_alarms, cw_alarm_history)
├── alarm_eval.go               # Alarm evaluator (EvaluateAlarms): periods, DatapointsToAlarm, TreatMissingData
├── dashboards.go               # Dashboards: validation (ValidateDashboardBody), CRUD (cw_dashboards), byte-for-byte bodies
├── dashboard_shares.go         # Read-only share links (cw_dashboard_shares, SHA-256 of tokens)
├── insights_eval.go            # Metrics Insights evaluation (EvalInsights) used by GetMetricData
├── insights/                   # Metrics Insights SQL parser
├── dashboard/                  # Dashboard bodies: rows, variables, widget evaluation (all languages), Terraform export, builtin/
├── model/                      # MetricID, Datum, Agg, statistics, units, tag -> dimension rules
├── sketch/                     # mergeable quantile sketch (Datadog agent key mapping)
├── metricmath/                 # GetMetricData expressions
├── promql/                     # PromQL subset (parser + evaluator over a Storage interface)
└── ingest/                     # payload converters: datadog, otlp, promrw, statsd, cumulative (delta), pb (protowire)
deploy/helm/cloudwatch/         # Helm chart (extraPorts: otlp-grpc 4317/TCP, statsd 8125/UDP)
docs/cloudwatch/                # README, intake, api-reference, architecture, configuration
examples/cloudwatch/            # quick-start script, compose stack with OTel/Prometheus/Datadog/Grafana, k8s
```

## Patterns

- **One data model.** Every intake converts to `model.Datum` in `pkgs/v1/cloudwatch/ingest/<intake>` and stores
  through `intake.Sink` / `Engine.Put`. Readers never know which intake wrote a metric.
- **Counters are increments.** Set `Datum.Kind = model.KindCounter` and store per-interval deltas; use
  `ingest/cumulative` for cumulative inputs. The Prometheus API turns them back into running totals.
- **Tags → dimensions** only through `model.DimensionBuilder` (namespace override, limits, repeated keys).
- **Payload decoding without heavy deps.** Datadog and remote_write protobufs are read with `ingest/pb`
  (protowire); only OTLP uses generated types (`go.opentelemetry.io/proto/otlp`).
- **Wire compatibility.** CloudWatch shapes live in `protocol/types.go` with JSON names = AWS member names; the same
  structs serve Query (via `DecodeQuery`), JSON and CBOR. Errors use the Query code plus the Smithy shape name.
- **Accounts.** Use `handlers.AccountFrom(ctx, default)` (SigV4) or `intake.Authenticator` (API keys); never read
  or write another account's series or alarms.
- **Alarms echo their configuration.** Every `PutMetricAlarm` member is stored as received (dimension order,
  `ReturnData`, optional members unset) and returned unchanged by `DescribeAlarms`, so Terraform sees no drift. Alarm
  API errors are `cloudwatch.APIError{Code}` with the CloudWatch code (`ValidationError`, `ResourceNotFound`, ...);
  handlers map them with `alarmError`. Alarm ARNs use `cloudwatch.region` (`Options.Region`).

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/cloudwatch/server:cloudwatch-server` |
| Exercise every intake | `examples/cloudwatch/commands/quick-start.sh` |
| Run tests | `bazel test //apps/go/cloudwatch/... //pkgs/v1/cloudwatch/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `BOOT=1 deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service cloudwatch` |

## Adding a CloudWatch action

1. Add input/output shapes to `protocol/types.go` (JSON tags = AWS member names, `xml` tags for responses).
2. Register the action in the `actions` map (`handlers/handlers.go`) and implement it in `handlers/actions_*.go`;
   domain logic goes in `pkgs/v1/cloudwatch`.
3. Test it in `handlers/tests` over at least the JSON and CBOR protocols (and Query for list members).
4. Document it in `docs/cloudwatch/api-reference.md`.

## Dashboards

- Bodies are stored as received (`Dashboard.Body` bytes) and only *read* by `pkgs/v1/cloudwatch/dashboard`; never
  re-marshal a body that goes back to the API, or Terraform will see drift. Unknown properties must stay valid.
- Widget queries go through `dashboard.Evaluator.Metric`: metric rows, metric math and `SELECT` become one
  `GetMetricData` call; PromQL rows are evaluated by `promapi.RangeSeries` and passed as `DataQuery.Precomputed`.
- The UI authorizes the signed-in principal with OpenIAM (`ui.Options.IAM`): `GetDashboard`, `PutDashboard`,
  `ListDashboards`, `DeleteDashboards` on the dashboard ARN and `GetMetricData` for widget data. Share links
  (`/shared/<token>`) are served without sign-in through `sharedui.Server.SetPublic`.
- Built-in dashboards are JSON files in `pkgs/v1/cloudwatch/dashboard/builtin` (validated by a test).

## Adding an intake

1. Write a converter in `pkgs/v1/cloudwatch/ingest/<name>` returning `[]model.Datum` (with tests and real payloads).
2. Register an HTTP route in `apps/go/cloudwatch/server/intake` (or a listener package), authenticate with
   `intake.Authenticator`, store with `Sink.Store(ctx, "<name>", account, data)`.
3. Add config under `intake.<name>`, the UI snippet in `ui/templates/intake.html`, docs in `docs/cloudwatch/intake.md`.

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/cloudwatch/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/cloudwatch/terraform/main.tf](../../examples/cloudwatch/terraform/main.tf), embedded by
`examples/cloudwatch/terraform/example.go`, so the tab always shows the tested example. **When OpenCloudWatch's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.

## LLM documentation (`llm.txt`)

[`apps/go/cloudwatch/server/llm.txt`](../../apps/go/cloudwatch/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.
