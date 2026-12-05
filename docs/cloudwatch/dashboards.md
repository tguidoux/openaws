# Dashboards

OpenCloudWatch dashboards show any metric it stores, whatever the intake that wrote it (CloudWatch API, Datadog,
OTLP, Prometheus remote_write, StatsD). They are CloudWatch dashboards: the same API (`PutDashboard`,
`GetDashboard`, `ListDashboards`, `DeleteDashboards`), the same [dashboard body format][body] and the official
Terraform `aws_cloudwatch_dashboard` resource. The web UI adds a Datadog-like editor on top.

[body]: https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/CloudWatch-Dashboard-Body-Structure.html

## API

| Action | Behavior |
|--------|----------|
| `PutDashboard` | `DashboardName` (1–255 of `A-Za-z0-9-_`), `DashboardBody` (JSON, ≤ 1 MB, ≤ 500 widgets). Creates or replaces the dashboard. The body is stored and returned **byte for byte**, so `terraform plan` shows no drift. An invalid body returns `InvalidParameterInput` (`DashboardInvalidInputError`) with `DashboardValidationMessages` (`DataPath` + `Message`, e.g. `/widgets/0/type`). |
| `GetDashboard` | `DashboardName`; returns `DashboardArn`, `DashboardBody`, `DashboardName`, or `ResourceNotFound` (`DashboardNotFoundError`, 404). |
| `ListDashboards` | `DashboardNamePrefix` (`A-Za-z0-9.-_`), `NextToken`; up to 1,000 `DashboardEntries` (`DashboardName`, `DashboardArn`, `LastModified`, `Size`) per page, sorted by name. |
| `DeleteDashboards` | `DashboardNames` (1–100). Existing dashboards are deleted even when some are missing; missing ones are then reported with `ResourceNotFound`. Share links of deleted dashboards are revoked. |

Dashboards are partitioned by account and global (their ARN has no region):
`arn:aws:cloudwatch::<account>:dashboard/<name>`. All three wire protocols (Query/XML, JSON 1.0, RPCv2 CBOR) are
supported, SigV4 signing service `monitoring`.

```bash
aws --endpoint-url http://localhost:9340 cloudwatch put-dashboard --dashboard-name ops \
  --dashboard-body '{"widgets":[{"type":"metric","x":0,"y":0,"width":12,"height":6,
    "properties":{"region":"us-east-1","metrics":[["MyApp","Latency","Service","api",{"stat":"p99"}]]}}]}'
aws --endpoint-url http://localhost:9340 cloudwatch get-dashboard --dashboard-name ops
aws --endpoint-url http://localhost:9340 cloudwatch list-dashboards --dashboard-name-prefix o
aws --endpoint-url http://localhost:9340 cloudwatch delete-dashboards --dashboard-names ops
```

### Validation

The body must be a JSON object with a `widgets` array. Each widget has a `type` (`metric`, `text`, `alarm`,
`explorer`; `log` and `custom` are accepted but not rendered), `properties`, and optional `x` (0–23), `y`, `width`
(1–24, default 6) and `height` (default 6) on the 24-column grid; `x + width` must be ≤ 24. Metric widgets need
`region` and `metrics` (or `annotations`); `view` is `timeSeries`, `singleValue`, `gauge`, `bar`, `pie`, `table` or
`heatmap` (extension). In a `metrics` row, the rendering properties object must be the last item. Top-level `start`,
`end` (strings), `periodOverride` (`auto` / `inherit`) and `variables` are checked. Unknown properties are
**accepted and kept**, so openaws extensions round-trip and AWS ignores them.

## Query languages

A metric widget's `metrics` array can mix these rows; formulas can reference any row by `id`.

| Language | Row | Notes |
|----------|-----|-------|
| CloudWatch metric | `["MyApp", "Latency", "Service", "api", {"stat": "p99", "id": "m1"}]` | `stat` defaults to the widget's `stat`, then `Average`; `.` and `...` shorthands work. Every statistic: `p99`, `tm90`, `IQM`, … |
| Metric math | `[{"expression": "100 * errors / requests", "label": "Error rate"}]` | the `GetMetricData` metric math (`RATE`, `DIFF`, `FILL`, `SUM(...)`, …). |
| Metrics Insights SQL | `[{"expression": "SELECT AVG(CPU) FROM SCHEMA(App, host) GROUP BY host ORDER BY MAX() DESC LIMIT 10"}]` | also in `GetMetricData`; one series per group. |
| PromQL (openaws extension) | `[{"expression": "sum by (job) (rate(http_requests_total[5m]))", "queryLanguage": "PromQL"}]` | the [Prometheus query API](api-reference.md#prometheus-query-api) engine (`prometheus.enabled`); `rate()` on counters stored as deltas, `topk`, `sum by`, … (no `histogram_quantile`: use the `p99` statistic of a metric row or a heatmap for distributions) |

All languages read the same storage, so counters, gauges and percentile sketches come out right in each. A PromQL
row is evaluated with the widget's period as step and can be referenced by metric math like a metric.

### Metrics Insights

```sql
SELECT AVG | COUNT | MAX | MIN | SUM (metricName)
FROM namespace | SCHEMA(namespace [, dimensionName ...])
[ WHERE dimension = 'value' | != 'value' | LIKE 'pre%' | NOT LIKE '%x' [ AND ... ] ]
[ GROUP BY dimension [, ...] ]
[ ORDER BY AVG() | COUNT() | MAX() | MIN() | SUM() [ ASC | DESC ] ]
[ LIMIT n ]          -- at most 500 series
```

Keywords are case insensitive; namespaces, metric and dimension names that are not plain identifiers (or are
keywords) go in double quotes, values in single quotes. `FROM ns` matches every series of the metric whatever its
dimensions; `SCHEMA(ns, a, b)` only the series with exactly the dimensions `a` and `b`. Matching series are merged
per period before the function is applied (`AVG` is the average of all observations). Series without a `GROUP BY`
dimension go in the group `Other`. `AWS.AccountId` (and `CURRENT_ACCOUNT_ID()`) is the caller's account.
`LIKE` is an openaws extension; `tag.<key>` filters never match (resource tags are not stored).

## Widgets

| Widget | Body |
|--------|------|
| Time series (lines, stacked areas) | `metric`, `view: timeSeries`, `stacked` |
| Single value with sparkline and thresholds | `metric`, `view: singleValue`, `sparkline`, `annotations.horizontal` |
| Gauge | `metric`, `view: gauge`, `yAxis.left.min/max` |
| Bar / top list | `metric`, `view: bar` |
| Pie | `metric`, `view: pie` |
| Table (last, min, max, avg, sum) | `metric`, `view: table` |
| Heatmap (distribution from the percentile sketches) | `metric`, `view: heatmap` (extension) |
| Text (markdown) | `text`, `markdown` |
| Alarm status | `alarm`, `alarms` (ARNs) |
| Explorer: one graph per value of a dimension | `explorer`, `metrics` (`metricName`, `namespace` or `resourceType`, `stat`), `labels` (`key`, `value`) filters, `splitBy` |

Common properties: `title`, `region`, `period`, `stat`, `yAxis` (`left`/`right` `min`/`max`),
`annotations.horizontal` (thresholds) and `vertical`, `annotations.alarms` (alarm thresholds), `legend.position`
(`hidden`), `setPeriodToTimeRange`, `liveData`, and per row `label`, `color`, `yAxis` (`right`), `id`, `visible`.
Time series also show the state changes of the alarms on their metrics.

With `periodOverride: auto` (default) the period grows with the time range (at most ~360 points per series); with
`inherit` each widget keeps its `period`.

### Variables

The AWS `variables` member: a `property` variable sets a dimension (`property: "host"`) or the `region` in every
metric row; a `pattern` variable (`pattern: "\\$host"`) replaces text in every string of the body, including PromQL
and SQL expressions. Values come from `values` or, in the UI, from the dimension values of the stored metrics; the
current values are in the URL (`?var.host=web-1`).

## Web UI

**Dashboards** in the OpenCloudWatch UI:

- **List**: search, created by, last modified, size, create, clone and delete; built-in dashboards below.
- **View**: the 24-column grid, a time range picker (relative, custom absolute, drag on a graph to zoom), variable
  dropdowns, and the panel header's **Refresh** control (auto-refresh reloads the widgets in place). Range and
  variables are in the URL (`?start=-PT3H&end=&var.<id>=`) so a view can be shared.
- **Edit**: drag widgets by their header and resize them by their corner; **Add widget** opens a widget picker;
  each widget opens in a side panel with a **live preview** and a query builder: metric autocomplete across
  namespaces, dimension name/value pickers fed by the stored metrics, statistic, functions (rate, diff, fill), a
  "group by → top N" shortcut that writes Metrics Insights SQL, formulas over query ids, and a switch per query
  between *Builder*, *Formula*, *SQL* and *PromQL*. **Variables** edits the template variables. Clone or remove a
  widget from its header. **Save** calls `PutDashboard`; validation errors show their data paths.
- **JSON**: the raw `DashboardBody` with validation messages.
- **Export as Terraform**: an `aws_cloudwatch_dashboard` block with `jsonencode(...)` of the body.
- **Add to dashboard** on a metric's page adds a time series of that metric to a new or existing dashboard.
- **Built-in dashboards** (read-only, cloneable): Host (node-exporter), Kubernetes (kube-state-metrics, kubelet /
  cAdvisor), Proxmox VE (pve-exporter) and OpenCloudWatch self-monitoring (`opencloudwatch_*`), in PromQL.
- **Share links** (openaws extension): read-only links `/shared/<token>` that work without signing in, with an
  optional expiry and a fixed time range, revocable from the **Share** dialog. Only the SHA-256 of the token is
  stored; a link only runs its own dashboard's widget queries; every access is logged and counted.

### Access control

With OpenIAM (`openaws.iam.url`), the API authorizes `cloudwatch:PutDashboard`, `GetDashboard`, `DeleteDashboards`
on `arn:aws:cloudwatch::<account>:dashboard/<name>` and `ListDashboards` on `…:dashboard/<prefix>*`. The UI checks
the same actions for the signed-in principal: the list needs `ListDashboards`, a dashboard `GetDashboard`, every
widget query `cloudwatch:GetMetricData` (like the Prometheus query API), edit controls appear only with
`PutDashboard` on that dashboard, and share links are created and revoked only with `PutDashboard`.

## Terraform

```hcl
resource "aws_cloudwatch_dashboard" "service" {
  dashboard_name = "my-service"
  dashboard_body = jsonencode({
    widgets = [{
      type = "metric", x = 0, y = 0, width = 12, height = 6
      properties = {
        region  = "us-east-1"
        title   = "Requests"
        metrics = [
          ["MyApp", "Requests", "Service", "api", { stat = "Sum" }],
          [{ expression = "sum(rate(http_requests_total[5m]))", queryLanguage = "PromQL" }],
          [{ expression = "SELECT AVG(Latency) FROM SCHEMA(MyApp, Service) GROUP BY Service" }],
        ]
      }
    }]
  })
}
```

Create, update, read without drift, import (`terraform import aws_cloudwatch_dashboard.service my-service`) and
destroy work with provider v5 and v6. The full example is
[examples/cloudwatch/terraform/main.tf](../../examples/cloudwatch/terraform/main.tf).

## Not supported

Cross-account and cross-region dashboards, anomaly detection bands, Logs Insights (`log`) and Lambda (`custom`)
widgets (accepted in bodies, not rendered), `SEARCH()` expressions, `GetMetricWidgetImage`, and resource tags in
Metrics Insights (`tag.<key>`).
