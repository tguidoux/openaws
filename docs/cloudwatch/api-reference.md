# API reference

## CloudWatch API

Endpoint: `http://<host>:9340` (`AWS_ENDPOINT_URL_CLOUDWATCH`). Requests are signed with SigV4 using the
`monitoring` signing name (what the AWS SDKs use for CloudWatch); the region must be `cloudwatch.region`. With
`auth.enabled: false` every request is accepted and uses `cloudwatch.accountId`.

### Protocols

| Protocol | Request | Response |
|----------|---------|----------|
| Smithy RPC v2 CBOR (SDK/CLI default) | `POST /service/GraniteServiceVersion20100801/operation/<Action>`, `Smithy-Protocol: rpc-v2-cbor`, CBOR body | CBOR, timestamps as tag 1 epoch seconds |
| AWS JSON 1.0 | `POST /`, `X-Amz-Target: GraniteServiceVersion20100801.<Action>`, `application/x-amz-json-1.0` | JSON, epoch-second timestamps |
| AWS Query | `POST /` form `Action=<Action>&Version=2010-08-01&...` (lists as `Name.member.N`) | XML (`<ActionResponse xmlns="http://monitoring.amazonaws.com/doc/2010-08-01/">`) |

Errors follow each protocol: Query `<ErrorResponse><Error><Type>Sender</Type><Code>…</Code>`; JSON/CBOR
`{"__type": "<Shape>", "message": "…"}` plus `x-amzn-query-error: <Code>;Sender` (CloudWatch is
`awsQueryCompatible`, so SDKs expose the same codes whatever the protocol).

| Code (Query) | JSON/CBOR `__type` | HTTP | When |
|--------------|--------------------|------|------|
| `InvalidParameterValue` | `InvalidParameterValueException` | 400 | invalid value, period, statistic, unit, limit exceeded |
| `MissingParameter` | `MissingRequiredParameterException` | 400 | required member missing |
| `InvalidParameterCombination` | `InvalidParameterCombinationException` | 400 | `Value`/`Values`/`StatisticValues` combination |
| `InvalidNextToken` | `InvalidNextToken` | 400 | bad pagination token |
| `InvalidAction` | `InvalidAction` | 400 | action not implemented (alarms, dashboards, ...) |
| `InternalServiceError` | `InternalServiceFault` | 500 | storage failure |
| `MissingAuthenticationTokenException`, `InvalidClientTokenId`, `SignatureDoesNotMatch`, `InvalidSignatureException`, `IncompleteSignature` | same | 403 | SigV4 failures |

### PutMetricData

`Namespace` (required, not `AWS/...`), `MetricData` (1–1000) and/or `EntityMetricData[].MetricData` (entities are
ignored). Per datum: `MetricName` (≤255), `Dimensions` (≤30, unique names, values ≤1024), `Timestamp` (default now),
exactly one of `Value`, `Values` (+`Counts`, ≤150) or `StatisticValues` (`SampleCount`, `Sum`, `Minimum`, `Maximum`),
`Unit` (CloudWatch standard units, default `None`), `StorageResolution` (1 or 60; every datum is stored at 1-second
resolution anyway). Values must be finite with |v| ≤ 2^360. Data older than the longest retention or more than two
weeks ahead is accepted and dropped.

### ListMetrics

`Namespace`, `MetricName`, `Dimensions` (≤10 filters; `Value` optional — a metric matches when it has every filtered
dimension), `RecentlyActive=PT3H`, `NextToken`. Pages of 500, sorted by namespace, name and dimensions.

### GetMetricStatistics

`Namespace`, `MetricName`, `Dimensions` (exact match), `StartTime`, `EndTime`, `Period`, `Statistics` and/or
`ExtendedStatistics` (≤10 together), `Unit` (only matches metrics stored with that unit). At most 1440 datapoints.
Periods: 1, 5, 10, 30 (data younger than 3 hours) or a multiple of 60 seconds; periods are aligned on the epoch.

### GetMetricData

`MetricDataQueries` (≤500) with `Id` (lowercase first letter), `MetricStat` (`Metric`, `Period`, `Stat`, `Unit`) or
`Expression`, `Label`, `ReturnData`, `Period`; `StartTime`, `EndTime`, `ScanBy` (`TimestampDescending` default or
`TimestampAscending`), `MaxDatapoints` (default 100,800) and `NextToken` (results are paged across queries).

Metric math: `+ - * / ^`, parentheses, numbers, query IDs, `METRICS()` / `METRICS("prefix")`, `SUM`, `AVG`, `MIN`,
`MAX`, `STDDEV` (across an array), `ABS`, `CEIL`, `FLOOR`, `SQRT`, `LOG`, `LOG10`, `EXP`, `RATE`, `DIFF`,
`DIFF_TIME`, `FILL(m, value)`, `PERIOD(m)`. Series are joined on their timestamps. An expression must return one
time series. Metrics Insights (`SELECT`) and `SEARCH()` are not supported.

### Statistics

`SampleCount`, `Sum`, `Average`, `Minimum`, `Maximum`, percentiles `pNN` / `pNN.N`, trimmed mean `tmNN` /
`tm(a%:b%)`, `IQM`, winsorized mean `wmNN`, trimmed count `tcNN`, trimmed sum `tsNN`. Percentile-based statistics
come from mergeable sketches (~1% relative accuracy, clamped to the exact min/max) and are not available for data
sent as `StatisticValues` or OTLP summaries.

## Prometheus query API

Enabled with `prometheus.enabled`. Authenticated like the intakes (basic auth access key ID / secret, or bearer);
results are scoped to the key's account. Compatible with Grafana's Prometheus data source.

| Endpoint | Notes |
|----------|-------|
| `GET/POST /api/v1/query` | `query`, `time`, `timeout` |
| `GET/POST /api/v1/query_range` | `query`, `start`, `end`, `step` (≤11,000 steps) |
| `GET/POST /api/v1/series` | `match[]` (required), `start`, `end`, `limit` |
| `GET/POST /api/v1/labels` | optional `match[]`, `start`, `end` |
| `GET /api/v1/label/<name>/values` | optional `match[]` |
| `GET /api/v1/metadata` | type `counter` / `gauge`, help = namespace + name, unit |
| `GET /api/v1/status/buildinfo`, `/api/v1/status/runtimeinfo` | for Grafana's version detection |

Series labels: `__name__` = metric name with invalid characters replaced by `_` (`system.load.1` → `system_load_1`),
`cloudwatch_namespace` = namespace, and one label per dimension (sanitized names). Each stored bucket is one sample:
1-second buckets for the last 24 hours, then 1-minute and 1-hour rollups. Gauges expose the bucket's last value;
counters expose a running total of their increments.

Supported PromQL: selectors (`=`, `!=`, `=~`, `!~`, offset), range vectors, arithmetic/comparison/set operators with
`bool`, `on()`/`ignoring()` one-to-one matching, aggregations (`sum`, `avg`, `min`, `max`, `count`, `group`,
`stddev`, `stdvar`, `topk`, `bottomk`, `quantile`) with `by`/`without`, and functions `rate`, `irate`, `increase`,
`delta`, `idelta`, `resets`, `changes`, `*_over_time`, `abs`, `ceil`, `floor`, `round`, `sqrt`, `exp`, `ln`, `log2`,
`log10`, `sgn`, `clamp*`, `time`, `timestamp`, `vector`, `scalar`, `sort`, `sort_desc`, `absent`, `label_replace`.
Not supported: subqueries, `group_left`/`group_right`, `histogram_quantile`, `@` modifier.

## Intakes

See [intake.md](intake.md) for the Datadog, OTLP, remote_write and StatsD endpoints.
