# Intakes

Every intake converts its payload to CloudWatch data points: **Namespace + MetricName + Dimensions**, a timestamp,
a unit and an aggregate (count, sum, min, max, last value and a percentile sketch). All of them are on the API port
(9340) except OTLP/gRPC (4317) and StatsD (8125/udp). Each intake can be disabled in the
[configuration](configuration.md#intakes-intake).

## Authentication and accounts

| Intake | API key | SigV4 (long-term or temporary credentials) | IAM action (OpenIAM) |
|--------|---------|---------------------------------------------|----------------------|
| CloudWatch API | — | service `monitoring` | `cloudwatch:<Action>` |
| Datadog | `DD-API-KEY` header (or `api_key` query parameter) | service `monitoring` or `aps` | `cloudwatch:PutMetricData` |
| OTLP/HTTP | `Authorization: Bearer <key>` (or `api-key` / `x-api-key` header) | service `monitoring` or `aps` | `cloudwatch:PutMetricData` |
| OTLP/gRPC | `authorization: Bearer <key>` (or `api-key` / `x-api-key`) gRPC metadata | SigV4 in the gRPC metadata (see below) | `cloudwatch:PutMetricData` |
| remote_write | basic auth: username = access key ID, password = secret access key (or bearer) | service `monitoring` or `aps` (Prometheus / Alloy `sigv4`) | `cloudwatch:PutMetricData` |
| Prometheus query API | same as remote_write (Grafana basic auth) or bearer | service `monitoring` or `aps` (Grafana SigV4 auth) | `cloudwatch:GetMetricData` |
| StatsD | none (UDP): metrics go to `intake.statsd.accountId` (default `cloudwatch.accountId`) | — | — |

The **API key** is an openaws access key's **secret access key**, or `<accessKeyId>:<secretAccessKey>`. The access key ID
alone is accepted only with `intake.acceptAccessKeyId: true` (it is not secret). Keys are created on the UI
Credentials page, with the `openaws` CLI (admin API) or seeded with `auth.initialCredentials`. Data is stored in the
**account of the key** (`accountId` of the credential): two keys with different accounts see different metrics.
Intake authentication follows `auth.enabled` unless `intake.requireApiKey` is set.

### SigV4 and temporary credentials (IRSA, pod identity)

Every HTTP intake and the Prometheus query API also accept **AWS SigV4-signed requests**, verified exactly like the
CloudWatch API (credential scope region `cloudwatch.region`, 15-minute replay window, payload hash). The signing
service may be `monitoring` (CloudWatch) or `aps` (the default of the Prometheus and Grafana Alloy `sigv4` clients).
With OpenIAM (`openaws.iam.url`) the credentials may be **temporary STS credentials** — `AssumeRole`,
`AssumeRoleWithWebIdentity` (IRSA / Kubernetes pod identity) — sent with `X-Amz-Security-Token`: the session's expiry,
the role's policies, session policies and the role's account apply, and metrics are stored in the account of the
identity. A role needs `cloudwatch:PutMetricData` to push and `cloudwatch:GetMetricData` to query.

Temporary credentials also work as an API key: `<accessKeyId>:<secretAccessKey>` (basic auth, bearer, `DD-API-KEY`)
plus the session token in the `X-Amz-Security-Token` header (`x-amz-security-token` gRPC metadata). Without OpenIAM
only long-term keys of the local credential store are accepted.

**OTLP/gRPC with SigV4**: send `authorization: AWS4-HMAC-SHA256 ...`, `x-amz-date`, `x-amz-content-sha256:
UNSIGNED-PAYLOAD` and (temporary credentials) `x-amz-security-token` as gRPC metadata. The signature covers `POST` on
`/opentelemetry.proto.collector.metrics.v1.MetricsService/Export` with the `:authority` as `host`.

Grafana Alloy with IRSA (no access key anywhere, see
[examples/cloudwatch/alloy-irsa](../../examples/cloudwatch/alloy-irsa)):

```alloy
prometheus.remote_write "opencloudwatch" {
  endpoint {
    url = "http://cloudwatch.openaws:9340/api/v1/write"
    sigv4 {
      region       = "us-east-1"
      service_name = "monitoring"   // "aps" (the default) is accepted too
    }
  }
}
```

with `AWS_ROLE_ARN`, `AWS_WEB_IDENTITY_TOKEN_FILE` and `AWS_ENDPOINT_URL_STS` (OpenIAM) in the pod environment.

## Mapping rules (all intakes)

- Tags / attributes / labels become **dimensions**. A Datadog tag `key:value` gives dimension `key=value`; a bare
  tag `canary` gives `canary=true`; repeated keys are joined (`role:web`, `role:db` → `role=db,web`).
- The namespace is the intake's configured namespace, unless the metric carries a `cloudwatch.namespace` tag or
  attribute (`cloudwatch_namespace` label for Prometheus), which overrides it.
- At most 30 dimensions are kept (CloudWatch limit, by name order); names are cut at 255 and values at 1024 characters.
- Units are mapped to CloudWatch units (Datadog `millisecond` / UCUM `ms` → `Milliseconds`, `By` → `Bytes`,
  `{requests}` → `Count`, ...); unknown units become `None`.
- **Counters** (Datadog `count` and `rate` with an interval, OTLP monotonic sums, StatsD `c`) are stored as
  per-interval increments, so the CloudWatch `Sum` statistic is the increase over the period. The Prometheus query
  API exposes them as running totals, so `rate()` and `increase()` work as usual.

## Datadog

Configure the agent (or any Datadog client) with `dd_url: http://<host>:9340` and `api_key: <secret access key>`.

| Endpoint | Payload |
|----------|---------|
| `POST /api/v1/series` | JSON `{"series":[{"metric","points":[[ts,value]],"type","interval","host","device","tags"}]}` |
| `POST /api/v2/series` | JSON (`type` 0-3, `points:[{timestamp,value}]`, `resources`) or protobuf `MetricPayload` (agent default) |
| `POST /api/v1/distribution_points` | JSON `points:[[ts,[values...]]]` |
| `POST /api/beta/sketches` | protobuf `SketchPayload` (DogStatsD distributions); bins are imported as-is |
| `GET /api/v1/validate` | key validation (`{"valid":true}`) |
| `POST /api/v1/check_run`, `/intake/`, `/api/v1/metadata`, `/api/v2/host_metadata`, `/api/v1/events`, `/api/v2/events` | accepted and discarded |

Namespace: `intake.datadog.namespace` (default `Datadog`). The `host` (v1 field or v2 `host` resource) becomes the
`host` dimension; other v2 resources become dimensions named after their type. Gzip, deflate and zstd bodies are
accepted. Successful requests answer `202`.

## OpenTelemetry (OTLP)

| Transport | Endpoint |
|-----------|----------|
| OTLP/HTTP | `POST http://<host>:9340/v1/metrics`, `application/x-protobuf` or `application/json`, optional gzip/zstd |
| OTLP/gRPC | `<host>:4317`, `opentelemetry.proto.collector.metrics.v1.MetricsService/Export`, gzip supported |

```bash
export OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://localhost:9340/v1/metrics
export OTEL_EXPORTER_OTLP_METRICS_HEADERS="Authorization=Bearer <secret access key>"
```

- Namespace: `intake.otlp.namespace` (default `OTLP`) + `/<service.name>` when the resource has one (`OTLP/checkout`).
- Dimensions: every data point attribute, plus the resource attributes listed in `intake.otlp.resourceAttributes`
  (default: `service.name`, `service.namespace`, `service.instance.id`, `service.version`, `deployment.environment`,
  `host.name`, `k8s.namespace.name`, `k8s.pod.name`, `k8s.deployment.name`, `k8s.node.name`, `container.name`,
  `cloud.region`, `cloud.availability_zone`).
- Gauge → value. Monotonic sum → counter (cumulative sums converted to deltas; the first point of a stream that
  started before the server sets the baseline). Non-monotonic sum → value.
- Histogram → count, sum, min, max and a sketch built by spreading each bucket's count over the bucket (like
  `histogram_quantile`). Exponential histogram → sketch from the bucket midpoints. Summary → statistic set
  (no percentiles). Cumulative histograms are converted to deltas.
- Rejected points are reported in the OTLP `partial_success` response.

## Prometheus remote_write

```yaml
remote_write:
  - url: http://<host>:9340/api/v1/write
    basic_auth: { username: <access key id>, password: <secret access key> }
    # or, with long-term or temporary (IRSA) AWS credentials:
    # sigv4: { region: us-east-1, service_name: monitoring }
```

Remote write 1.0 (`prometheus.WriteRequest`, snappy). `__name__` becomes the metric name, other labels the
dimensions, namespace `intake.remoteWrite.namespace` (default `Prometheus`) unless a `cloudwatch_namespace` label is
set. Samples are stored as sent (counters stay cumulative; read them with `rate()`/`increase()`). Staleness markers
and native histograms are skipped. Errors answer 4xx (not retried) or 5xx (retried by Prometheus).

## StatsD / DogStatsD

UDP on port 8125 (`intake.statsd.port`). Lines `name:value[:value...]|type[|@rate][|#tag,tag][|Ttimestamp]`, several
lines per packet. Types: `c` (summed, scaled by the sample rate), `g` (last value; `+N`/`-N` relative), `ms`
(Milliseconds), `h` and `d` (distributions), `s` (unique count). Events and service checks are ignored. Samples are
aggregated in memory and flushed every `intake.statsd.flushIntervalSeconds` (default 10) to the namespace
`intake.statsd.namespace` (default `StatsD`).

## Intake metrics

The server exports `opencloudwatch_intake_requests_total{intake,outcome}`,
`opencloudwatch_ingested_points_total{intake}` and `opencloudwatch_dropped_points_total{intake,reason}` on the metrics
port; data points older than the longest retention or more than two weeks in the future are dropped.
