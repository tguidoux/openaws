#!/usr/bin/env bash
#
# OpenCloudWatch — quick start: send metrics through every intake, then read
# them back with the AWS CLI and the Prometheus query API.
#
# Usage:
#   bazel run //apps/go/cloudwatch/server:cloudwatch-server   # in another terminal
#   ./examples/cloudwatch/commands/quick-start.sh
#
# The defaults match apps/go/cloudwatch/server/config.yaml (dev credentials).

set -euo pipefail

HOST="${OPENCLOUDWATCH_HOST:-localhost}"
ENDPOINT="http://${HOST}:${OPENCLOUDWATCH_PORT:-9340}"
STATSD_PORT="${OPENCLOUDWATCH_STATSD_PORT:-8125}"
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-AKIAIOSFODNN7EXAMPLE}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-dev-only-not-for-production}"
export AWS_REGION="${AWS_REGION:-us-east-1}"
export AWS_ENDPOINT_URL_CLOUDWATCH="${ENDPOINT}"
export AWS_PAGER=""
# Intake API key: the secret access key (or "<accessKeyId>:<secretAccessKey>").
KEY="${AWS_SECRET_ACCESS_KEY}"
NOW=$(date +%s)
iso() { date -u -r "$1" +%FT%TZ 2>/dev/null || date -u -d "@$1" +%FT%TZ; }

step() { printf '\n\033[1m▶ %s\033[0m\n' "$*"; }

step "CloudWatch API: PutMetricData (value, values/counts, statistic set)"
aws cloudwatch put-metric-data --namespace QuickStart --metric-name Latency --unit Milliseconds \
  --value 42 --dimensions Service=api
aws cloudwatch put-metric-data --namespace QuickStart --metric-data \
  '[{"MetricName":"Latency","Unit":"Milliseconds","Values":[10,20,30],"Counts":[5,3,1],"Dimensions":[{"Name":"Service","Value":"api"}]}]'
aws cloudwatch put-metric-data --namespace QuickStart --metric-name Requests --unit Count \
  --statistic-values SampleCount=10,Sum=120,Minimum=5,Maximum=20

step "Datadog: /api/v2/series"
curl -sf -X POST "${ENDPOINT}/api/v2/series" -H "DD-API-KEY: ${KEY}" -H 'Content-Type: application/json' \
  -d '{"series":[{"metric":"shop.orders","type":1,"points":[{"timestamp":'"${NOW}"',"value":3}],"resources":[{"type":"host","name":"web-1"}],"tags":["env:dev"]}]}'
echo

step "OTLP/HTTP: /v1/metrics (JSON)"
curl -sf -X POST "${ENDPOINT}/v1/metrics" -H "Authorization: Bearer ${KEY}" -H 'Content-Type: application/json' \
  -d '{"resourceMetrics":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"checkout"}}]},"scopeMetrics":[{"metrics":[{"name":"queue.depth","unit":"{items}","gauge":{"dataPoints":[{"timeUnixNano":"'"${NOW}"'000000000","asInt":"7"}]}}]}]}]}'
echo

step "DogStatsD: udp/${STATSD_PORT} (flushed every 10s)"
printf 'page.views:1|c|#env:dev\nrender.time:12|ms|#env:dev\n' | nc -u -w1 "${HOST}" "${STATSD_PORT}" || true

step "ListMetrics"
aws cloudwatch list-metrics --query 'Metrics[].[Namespace,MetricName]' --output text | sort

step "GetMetricStatistics (with percentiles)"
aws cloudwatch get-metric-statistics --namespace QuickStart --metric-name Latency --dimensions Name=Service,Value=api \
  --statistics Average Maximum SampleCount --extended-statistics p50 p99 --period 300 \
  --start-time "$(iso $((NOW - 600)))" --end-time "$(iso $((NOW + 60)))"

step "GetMetricData with metric math"
aws cloudwatch get-metric-data --start-time "$(iso $((NOW - 600)))" --end-time "$(iso $((NOW + 60)))" --metric-data-queries '[
  {"Id":"lat","MetricStat":{"Metric":{"Namespace":"QuickStart","MetricName":"Latency","Dimensions":[{"Name":"Service","Value":"api"}]},"Period":300,"Stat":"Average"},"ReturnData":false},
  {"Id":"seconds","Expression":"lat / 1000","Label":"Latency (s)"}]'

step "Prometheus query API (what Grafana uses)"
curl -sf -G "${ENDPOINT}/api/v1/query" -u "${AWS_ACCESS_KEY_ID}:${AWS_SECRET_ACCESS_KEY}" \
  --data-urlencode 'query=sum by (cloudwatch_namespace) (count_over_time({__name__=~".+"}[1h]))'
echo
