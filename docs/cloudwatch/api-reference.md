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
| `ValidationError` | `ValidationError` | 400 | invalid alarm configuration (`PutMetricAlarm`, `SetAlarmState`, ...) |
| `ResourceNotFound` | `ResourceNotFound` (`DashboardNotFoundError` for dashboards) | 404 | `DeleteAlarms` / `SetAlarmState` on a missing alarm; `GetDashboard` / `DeleteDashboards` on a missing dashboard |
| `InvalidParameterInput` | `DashboardInvalidInputError` | 400 | invalid `PutDashboard` name or body; carries `DashboardValidationMessages` (`DataPath`, `Message`) |
| `ResourceNotFoundException` | `ResourceNotFoundException` | 404 | tagging actions on a missing alarm ARN |
| `InvalidFormat` | `InvalidFormatFault` | 400 | `SetAlarmState` `StateReasonData` is not JSON |
| `LimitExceeded` | `LimitExceededFault` | 400 | more than 50 tags on an alarm |
| `InvalidAction` | `InvalidAction` | 400 | action not implemented (composite alarms, ...) |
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
`DIFF_TIME`, `FILL(m, value)`, `PERIOD(m)`. Series are joined on their timestamps. An expression returns one time
series, or several when it applies to an array (a grouped Metrics Insights query). `SEARCH()` is not supported.

**Metrics Insights**: an `Expression` starting with `SELECT` is a Metrics Insights query:
`SELECT AVG|COUNT|MAX|MIN|SUM(metric) FROM namespace | SCHEMA(namespace, dim, ...) [WHERE dim = 'v' | != 'v' [AND ...]]
[GROUP BY dim, ...] [ORDER BY FUNC() [ASC|DESC]] [LIMIT n]` (≤ 500 series). Matching series are merged per `Period`
(default: the period of the request's metrics, else 60 s or longer for long ranges); a grouped query returns one
result per group (`Label` = the group values, `Other` when a series lacks a `GROUP BY` dimension) and can be used by
metric math as an array (`SUM(q1)`). `LIKE` / `NOT LIKE` with `%` are an openaws extension; `tag.<key>` never
matches. See [dashboards.md](dashboards.md#metrics-insights).

### Dashboards

`PutDashboard`, `GetDashboard`, `ListDashboards` and `DeleteDashboards`, with the body stored byte for byte. See
[dashboards.md](dashboards.md) for members, validation, widgets and query languages.

| Action | Members / behavior |
|--------|--------------------|
| `PutDashboard` | `DashboardName` (1–255, `A-Za-z0-9-_`), `DashboardBody` (JSON ≤ 1 MB). Returns an empty `DashboardValidationMessages`; an invalid body returns `InvalidParameterInput` with the messages. |
| `GetDashboard` | `DashboardName`. Returns `DashboardArn` (`arn:aws:cloudwatch::<account>:dashboard/<name>`), `DashboardBody`, `DashboardName`. |
| `ListDashboards` | `DashboardNamePrefix`, `NextToken`. Pages of 1,000 `DashboardEntries` (`DashboardName`, `DashboardArn`, `LastModified`, `Size`). |
| `DeleteDashboards` | `DashboardNames` (1–100); existing ones are deleted, missing ones reported as `ResourceNotFound`. |

### Statistics

`SampleCount`, `Sum`, `Average`, `Minimum`, `Maximum`, percentiles `pNN` / `pNN.N`, trimmed mean `tmNN` /
`tm(a%:b%)`, `IQM`, winsorized mean `wmNN`, trimmed count `tcNN`, trimmed sum `tsNN`. Percentile-based statistics
come from mergeable sketches (~1% relative accuracy, clamped to the exact min/max) and are not available for data
sent as `StatisticValues` or OTLP summaries.

### Metric alarms

Alarms are stored per account on the kv store; their ARN is `arn:aws:cloudwatch:<cloudwatch.region>:<account>:alarm:<name>`.
Every configured member is echoed back by `DescribeAlarms` exactly as sent (dimension order, `ReturnData`, unset
optional members stay unset), so the Terraform `aws_cloudwatch_metric_alarm` resource (hashicorp/aws v5 and v6) can
create, read without drift, update, import and destroy alarms.

| Action | Members / behavior |
|--------|--------------------|
| `PutMetricAlarm` | `AlarmName` (≤255), `AlarmDescription` (≤1024), `ActionsEnabled` (default true), `OKActions` / `AlarmActions` / `InsufficientDataActions` (≤5 ARNs each), `EvaluationPeriods`, `DatapointsToAlarm` (1–`EvaluationPeriods`), `Threshold` or `ThresholdMetricId` (band operators only), `ComparisonOperator`, `TreatMissingData` (`missing` default, `breaching`, `notBreaching`, `ignore`), `Tags` (≤50, applied on creation only, like CloudWatch). Single metric: `Namespace`, `MetricName`, `Dimensions`, exactly one of `Statistic` / `ExtendedStatistic`, `Period` (10, 30 or a multiple of 60; `Period × EvaluationPeriods` ≤ 7 days), `Unit`, `EvaluateLowSampleCountPercentile` (percentiles). Metric math: `Metrics` (≤10 `MetricDataQuery`, exactly one returning data, two with `ThresholdMetricId`), mutually exclusive with the single-metric members (`InvalidParameterCombination`). New alarms start in `INSUFFICIENT_DATA`; an update keeps the state. |
| `DescribeAlarms` | `AlarmNames` (≤100) or `AlarmNamePrefix`, `StateValue`, `ActionPrefix`, `AlarmTypes` (`MetricAlarm`; `CompositeAlarm` returns nothing), `ChildrenOfAlarmName` / `ParentsOfAlarmName` (always empty), `MaxRecords` (1–100, default 50), `NextToken`. Returns `MetricAlarms` sorted by name (with `AlarmArn`, `StateValue`, `StateReason`, `StateReasonData`, `StateUpdatedTimestamp`, `StateTransitionedTimestamp`, `AlarmConfigurationUpdatedTimestamp`) and an empty `CompositeAlarms`. |
| `DescribeAlarmsForMetric` | `Namespace`, `MetricName` (required), `Dimensions` (exact set), `Statistic` / `ExtendedStatistic`, `Period`, `Unit`; matches single-metric alarms and `MetricStat` queries of metric math alarms. |
| `DeleteAlarms` | `AlarmNames` (1–100). When any alarm is missing nothing is deleted and `ResourceNotFound` is returned. |
| `SetAlarmState` | `AlarmName`, `StateValue`, `StateReason` (≤1023), `StateReasonData` (JSON). The state holds until the next evaluation. |
| `EnableAlarmActions`, `DisableAlarmActions` | `AlarmNames` (1–100); missing alarms are ignored. |
| `DescribeAlarmHistory` | `AlarmName`, `HistoryItemType` (`ConfigurationUpdate`, `StateUpdate`, `Action`), `StartDate`, `EndDate`, `ScanBy`, `MaxRecords` (default 100), `NextToken`. The last 200 items of each alarm are kept. |
| `TagResource`, `UntagResource`, `ListTagsForResource` | `ResourceARN` of an alarm; `Tags` / `TagKeys`. |

**Evaluation.** Every `alarms.evaluationIntervalSeconds` (default 60), each alarm is evaluated over its last
`EvaluationPeriods` complete periods (periods aligned on the epoch, the period in progress is not evaluated): the
statistic of the metric, or the expression returning data for metric math alarms (`ThresholdMetricId` reads the
threshold series per period). `ALARM` when at least `DatapointsToAlarm` (default `EvaluationPeriods`) periods breach,
`OK` when too few can breach, otherwise the state is kept. Missing periods follow `TreatMissingData`; with no data at
all the alarm goes to `INSUFFICIENT_DATA` (`missing`), `ALARM` (`breaching`), `OK` (`notBreaching`) or keeps its state
(`ignore`). Transitions write `StateReason` / `StateReasonData` like CloudWatch and a `StateUpdate` history item; the
actions of the new state are recorded as `Action` history items but **never delivered**.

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
