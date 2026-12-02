# Architecture

```mermaid
flowchart LR
  subgraph Intakes
    CW[CloudWatch API<br/>CBOR / JSON / Query] --> H[handlers]
    DD[Datadog /api/v*/series, sketches] --> I[intake]
    OH[OTLP/HTTP /v1/metrics] --> I
    OG[OTLP/gRPC :4317] --> I
    RW[remote_write /api/v1/write] --> I
    SD[StatsD udp :8125] --> I
  end
  H --> E[(Engine<br/>pkgs/v1/cloudwatch)]
  I -->|ingest/* converters| E
  E --> KV[(kv store<br/>memory / sqlite / badger / postgres)]
  E --> R1[GetMetricData / GetMetricStatistics / ListMetrics]
  E --> R2[Prometheus API + PromQL]
  E --> R3[Web UI]
```

## Data model

A **series** is `account + Namespace + MetricName + sorted Dimensions`; its ID is a hash of that identity. Every
intake converts its payload to `model.Datum` values: series identity, timestamp, unit, kind (gauge or counter) and an
aggregate `model.Agg`:

| Field | Meaning |
|-------|---------|
| `Count`, `Sum`, `Min`, `Max` | exact; merge losslessly |
| `Last`, `LastT` | most recent value (the Prometheus sample value of gauges) |
| `Sketch` | log-bucketed quantile sketch (DDSketch family, relative accuracy 1/128, same key mapping as the Datadog agent); absent for statistic sets |

Counters are stored as increments, so `Sum` over a period is the increase; cumulative inputs (OTLP cumulative sums and
histograms) are converted with a per-stream delta tracker (`ingest/cumulative`).

## Storage

`pkgs/v1/cloudwatch` stores everything in the shared transactional kv store (`pkgs/v1/common/kv`):

| Bucket | Key | Value |
|--------|-----|-------|
| `cw_series` | `<account>/<seriesID>` | `model.Series` (identity, unit, kind, first/last write, min/max timestamps, retention state) |
| `cw_points_raw` | `<account>/<seriesID>/<chunkStart>` | 1-second buckets of a 10-minute chunk |
| `cw_points_1m` | same | 1-minute buckets of a 6-hour chunk |
| `cw_points_1h` | same | 1-hour buckets of a 10-day chunk |

Each `Put` merges every datum into all three tiers in one transaction (read-modify-write of the affected chunks,
serialized by a mutex). There is no background rollup job: compaction (`Engine.Compact`, every
`retention.compactionIntervalSeconds`) only deletes chunks older than each tier's retention (24 h / 15 d / 63 d by
default) and series without data left.

Queries pick the finest tier that still covers the start time and whose resolution divides the period, then merge
buckets into periods aligned on the epoch. The Prometheus API reads individual buckets of that tier as samples.

## Packages

| Package | Role |
|---------|------|
| `pkgs/v1/cloudwatch` | Engine: Put, Query, Samples, ListMetrics, GetMetricData, GetMetricStatistics, Compact; metric alarms (`alarms.go`: CRUD, tags, history in the `cw_alarms` / `cw_alarm_history` buckets) and their evaluator (`alarm_eval.go`) |
| `pkgs/v1/cloudwatch/model` | MetricID, Datum, Agg, statistics parser, units, tag → dimension rules |
| `pkgs/v1/cloudwatch/sketch` | mergeable quantile sketch |
| `pkgs/v1/cloudwatch/metricmath` | GetMetricData expressions |
| `pkgs/v1/cloudwatch/promql` | PromQL parser and evaluator over a `Storage` interface |
| `pkgs/v1/cloudwatch/ingest/{datadog,otlp,promrw,statsd,cumulative,pb}` | intake payload converters |
| `apps/go/cloudwatch/server/protocol` | CloudWatch wire protocols (Query, JSON 1.0, RPCv2 CBOR) and errors |
| `apps/go/cloudwatch/server/handlers` | CloudWatch actions (`actions_put.go`, `actions_get.go`, `actions_alarms.go`) |
| `apps/go/cloudwatch/server/intake` | Datadog / OTLP/HTTP / remote_write HTTP routes and API-key authentication |
| `apps/go/cloudwatch/server/otlpgrpc`, `statsdudp` | OTLP/gRPC and StatsD listeners |
| `apps/go/cloudwatch/server/promapi` | Prometheus HTTP API on top of the engine |
| `apps/go/cloudwatch/server/ui` | Web UI |

The API port is routed by `router.go`: CloudWatch requests (detected by the CBOR path, the `X-Amz-Target` header or a
Query form) go through the SigV4 middleware; Prometheus API and intake routes use API-key authentication.

## Scaling

Run **one replica**. With `memory`, `sqlite` or `badger` the state is local to the pod. With `postgres` the data
survives the pod and can be read by several replicas, but writes are only serialized inside one process: two replicas
writing the same series chunk at the same moment can lose one of the updates (PostgreSQL READ COMMITTED
read-modify-write). StatsD aggregation, the OTLP cumulative-to-delta state and the alarm evaluator are also per process (several replicas
would each evaluate every alarm).
