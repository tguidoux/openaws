# OpenCloudWatch Examples

Ready-to-use examples for running OpenCloudWatch and sending it metrics from the AWS CLI/SDKs, Datadog, OpenTelemetry,
Prometheus and StatsD. See [docs/cloudwatch](../../docs/cloudwatch/README.md) for the full reference.

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/cloudwatch/server:cloudwatch-server` |
| Quick start (every intake + reads) | [`commands/quick-start.sh`](commands/quick-start.sh) |
| Docker | `docker run -p 9340:9340 -p 9341:9341 -p 4317:4317 -p 8125:8125/udp ghcr.io/tguidoux/openaws/cloudwatch-server:latest` |
| Full telemetry stack (OTel Collector, Prometheus, Datadog agent, Grafana) | `docker compose -f examples/cloudwatch/docker-compose/docker-compose.yml up` |
| Kubernetes manifests | `kubectl apply -f examples/cloudwatch/kubernetes/k8s.yaml` |
| Helm | `helm install cloudwatch deploy/helm/cloudwatch --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set cloudwatch.enabled=true --set cloudwatch.secret.serverSecret=...` |
| Grafana Alloy with IRSA (temporary credentials, no access key) | [`alloy-irsa/`](alloy-irsa/README.md) |
| Terraform (`hashicorp/aws`) | `cd examples/cloudwatch/terraform && terraform init && terraform apply` |

## Credentials

The CloudWatch API is signed with SigV4 (service name `monitoring`), like AWS. The other intakes take an **API key**:
the secret access key of an openaws access key (or `<accessKeyId>:<secretAccessKey>`). Create keys on the UI's
Credentials page, with the `openaws` CLI, or seed them with `auth.initialCredentials`. Metrics are stored in the
key's account. Every intake also accepts SigV4 (service `monitoring` or `aps`), including temporary STS credentials
from OpenIAM (IRSA / pod identity): see [`alloy-irsa/`](alloy-irsa/README.md).

## AWS CLI

```bash
export AWS_ENDPOINT_URL_CLOUDWATCH=http://localhost:9340 AWS_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production
aws cloudwatch put-metric-data --namespace MyApp --metric-name Latency --unit Milliseconds --value 42
aws cloudwatch list-metrics --namespace MyApp
```

## Datadog agent

```yaml
# datadog.yaml
api_key: <secret access key>
dd_url: http://localhost:9340
```

## OpenTelemetry

```bash
export OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://localhost:9340/v1/metrics
export OTEL_EXPORTER_OTLP_METRICS_HEADERS="Authorization=Bearer <secret access key>"
# or OTLP/gRPC: OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317
```

## Prometheus and Grafana

```yaml
# prometheus.yml
remote_write:
  - url: http://localhost:9340/api/v1/write
    basic_auth: { username: <access key id>, password: <secret access key> }
```

In Grafana, add a **Prometheus** data source with URL `http://localhost:9340` and basic auth (access key ID / secret).

## StatsD / DogStatsD

```bash
echo "page.views:1|c|#env:dev" | nc -u -w1 localhost 8125
```
