# OpenCloudWatch

OpenCloudWatch is a self-hosted metrics service that speaks the **AWS CloudWatch Metrics API** and also accepts
metrics from **Datadog**, **OpenTelemetry (OTLP)**, **Prometheus remote_write** and **StatsD/DogStatsD**. Every intake
stores into the same model (Namespace + MetricName + Dimensions), so a metric sent by a Datadog agent can be read with
`aws cloudwatch get-metric-statistics`, from Grafana (Prometheus query API) or in the web UI.

| Document | Description |
|----------|-------------|
| [Dashboards](dashboards.md) | Dashboards: API, body format, widgets, PromQL / SQL / metric math queries, editor, share links |
| [Intakes](intake.md) | Datadog, OTLP/HTTP, OTLP/gRPC, remote_write, StatsD: endpoints, mapping, authentication |
| [API reference](api-reference.md) | CloudWatch actions, protocols, error codes; Prometheus query API |
| [Architecture](architecture.md) | Data model, storage tiers, percentiles, packages |
| [Configuration](configuration.md) | Server configuration file format and options |
| [AGENTS.md](AGENTS.md) | Contributor guide (layout, patterns, common tasks) |

## Features

- **CloudWatch API**: `PutMetricData` (Value, Values/Counts, StatisticValues, EntityMetricData), `ListMetrics`
  (dimension filters, RecentlyActive, pagination), `GetMetricData` (MetricStat + metric math, pagination, ScanBy),
  `GetMetricStatistics` (standard + extended statistics: `p99`, `tm90`, `IQM`, `wm90`, `tc90`, `ts90`, ...),
  Metrics Insights `SELECT` queries in `GetMetricData`.
  All three wire protocols used by the AWS SDKs and CLI: **Smithy RPC v2 CBOR** (current default), **JSON 1.0** and
  **Query/XML**. SigV4 with the `monitoring` signing name.
- **Metric alarms**: `PutMetricAlarm` (single metric or metric math `Metrics`, `ThresholdMetricId`, tags),
  `DescribeAlarms`, `DescribeAlarmsForMetric`, `DeleteAlarms`, `SetAlarmState`, `EnableAlarmActions` /
  `DisableAlarmActions`, `DescribeAlarmHistory`, and `TagResource` / `UntagResource` / `ListTagsForResource` on alarm
  ARNs. A background evaluator (every 60 s by default) moves alarms between `OK`, `ALARM` and `INSUFFICIENT_DATA`
  (`EvaluationPeriods`, `DatapointsToAlarm`, `TreatMissingData`); actions are recorded in the history, not delivered.
  Works with the Terraform `aws_cloudwatch_metric_alarm` resource (create, read without drift, update, import, destroy).
- **Dashboards**: `PutDashboard`, `GetDashboard`, `ListDashboards`, `DeleteDashboards` in the CloudWatch dashboard
  body format (stored byte for byte; Terraform `aws_cloudwatch_dashboard`), and a Datadog-like editor in the web UI:
  drag-and-drop grid, widget picker, live preview, query builder, template variables, JSON and *Export as Terraform*,
  built-in dashboards and read-only share links. A widget can mix CloudWatch metrics, metric math, Metrics Insights
  SQL and PromQL, so one dashboard shows metrics from every intake. See [dashboards.md](dashboards.md).
- **Datadog**: `/api/v1/series`, `/api/v2/series` (JSON and agent protobuf), `/api/v1/distribution_points`,
  `/api/beta/sketches` (agent DDSketches imported bin for bin), `/api/v1/validate`; the agent's metadata/check_run
  endpoints are accepted and discarded. Works with the Datadog agent (`dd_url`), DogStatsD and the API clients.
- **OpenTelemetry**: OTLP/HTTP `/v1/metrics` (protobuf or JSON; gzip/zstd/deflate) and OTLP/gRPC (port 4317). Gauges,
  sums (cumulative → delta), histograms, exponential histograms and summaries.
- **Prometheus**: remote_write v1 `/api/v1/write`, and a PromQL query API (`/api/v1/query`, `/query_range`,
  `/series`, `/labels`, `/label/<name>/values`, `/metadata`) so Grafana's Prometheus data source works as-is.
- **StatsD / DogStatsD** over UDP (port 8125): counters, gauges, timers, histograms, distributions, sets, tags,
  sample rates.
- **Multi-tenant**: metrics are partitioned by the account of the access key that wrote them.
- **Storage** on the shared kv backends (memory, SQLite, BadgerDB, PostgreSQL) with three resolutions: 1-second
  buckets (24 h), 1-minute rollups (15 days) and 1-hour rollups (63 days), all configurable. Percentiles survive
  rollups (mergeable sketches, ~1% relative accuracy).
- **Web UI**: namespace/metric browser (dimensions as `name=value` chips: click one to filter on it), chart with
  statistic and range selection, alarms and their state (each alarm page shows its history: state changes,
  configuration updates, recorded actions), intake setup snippets, access keys.

## Quick Start

```bash
bazel run //apps/go/cloudwatch/server:cloudwatch-server
./examples/cloudwatch/commands/quick-start.sh     # sends through every intake and reads back
```

| Port | What |
|------|------|
| `9340` | CloudWatch API, Datadog intake, OTLP/HTTP, remote_write, Prometheus query API |
| `9341` | Web UI |
| `9342` | Prometheus metrics of the server itself (`opencloudwatch_*`) |
| `4317` | OTLP/gRPC |
| `8125/udp` | StatsD / DogStatsD |
| `8001` | Health (`/health`, non-local environments) |

```bash
export AWS_ENDPOINT_URL_CLOUDWATCH=http://localhost:9340 AWS_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production   # config.yaml dev key
aws cloudwatch put-metric-data --namespace MyApp --metric-name Latency --unit Milliseconds --value 42
aws cloudwatch get-metric-statistics --namespace MyApp --metric-name Latency --statistics Average \
  --extended-statistics p99 --period 60 --start-time 2026-01-01T00:00:00Z --end-time 2030-01-01T00:00:00Z
```

Intakes authenticate with an **API key** = the secret access key of an openaws access key (or
`<accessKeyId>:<secretAccessKey>`), or with AWS SigV4 (service `monitoring` or `aps`), including temporary STS
credentials (IRSA / pod identity); see [intake.md](intake.md).

## Terraform

Manage metric alarms with the official `hashicorp/aws` provider (v5 or v6): point the `cloudwatch` endpoint at
OpenCloudWatch.

```hcl
provider "aws" {
  region                      = "us-east-1"
  access_key                  = "AKIA..."
  secret_key                  = "..."
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true

  endpoints {
    cloudwatch = "http://localhost:9340"
  }
}

resource "aws_cloudwatch_metric_alarm" "high_latency" {
  alarm_name          = "api-high-latency"
  namespace           = "MyApp"
  metric_name         = "Latency"
  dimensions          = { Service = "api" }
  extended_statistic  = "p99"
  period              = 60
  evaluation_periods  = 5
  datapoints_to_alarm = 3
  threshold           = 500
  comparison_operator = "GreaterThanThreshold"
  treat_missing_data  = "notBreaching"
}
```

Supported: `aws_cloudwatch_metric_alarm` (single metric, extended statistics, metric math `metric_query`, tags,
import) and `aws_cloudwatch_dashboard` (body stored byte for byte, so plans stay clean; PromQL and Metrics Insights
widgets included; import). Alarms are evaluated against the stored metrics every `alarms.evaluationIntervalSeconds`;
alarm actions are recorded in the alarm history, not delivered. Composite alarms and CloudWatch Logs are not
supported.

Run it from [examples/cloudwatch/terraform](../../examples/cloudwatch/terraform/main.tf) against a local server (it uses the dev
key of `config.yaml`; pass your own with `-var access_key=... -var secret_key=...`):

```bash
cd examples/cloudwatch/terraform
terraform init && terraform apply
```

The web UI's **Terraform** tab shows this setup with the endpoint of the running server and the full example.
See [docs/terraform.md](../terraform.md) for a provider block covering every service.

## Deploy

| How | Command |
|-----|---------|
| Docker | `docker run -p 9340:9340 -p 9341:9341 -p 4317:4317 -p 8125:8125/udp ghcr.io/tguidoux/openaws/cloudwatch-server:latest` |
| Compose (with OTel Collector, Prometheus, Datadog agent, Grafana) | `docker compose -f examples/cloudwatch/docker-compose/docker-compose.yml up` |
| Helm | `helm install cloudwatch deploy/helm/cloudwatch --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set cloudwatch.enabled=true --set cloudwatch.secret.serverSecret=...` |

The chart exposes the OTLP/gRPC (TCP 4317) and DogStatsD (UDP 8125) ports through `extraPorts`. With
`storageType: sqlite` or `badger`, enable `persistence`; run one replica (see [architecture.md](architecture.md#scaling)).
See [examples/cloudwatch](../../examples/cloudwatch/README.md).

## Not supported

Composite alarms, alarm action delivery (SNS, Auto Scaling, EC2, ...), anomaly detection bands
(`ANOMALY_DETECTION_BAND`), Metrics Insights alarms, anomaly detection, Metric Streams, `SEARCH()` expressions,
`GetMetricWidgetImage`, cross-account/cross-region dashboards, Logs Insights and `custom` dashboard widgets, CloudWatch Logs,
cross-account queries (`AccountId` is ignored), Prometheus remote_write 2.0 / remote_read, native histograms, PromQL
subqueries and `group_left`/`group_right`. Unsupported CloudWatch actions return `InvalidAction`.
