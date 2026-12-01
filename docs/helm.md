# Helm charts

Every openaws service is deployed the same way. The charts live in [`deploy/helm`](../deploy/helm):

| Chart | Type | Purpose |
|-------|------|---------|
| `openaws-common` | library | All Kubernetes resources: Deployment, Service, Ingress, ConfigMap, Secret, PVC, HPA, PDB, NetworkPolicy, ServiceAccount, ServiceMonitor |
| `ssm`, `sqs`, `flags` | application | Thin service charts: `Chart.yaml`, `values.yaml` and `templates/all.yaml` (`{{ include "openaws.all" . }}`), plus anything specific to the service (for example the ssm-agent DaemonSet) |
| `openaws` | application | Umbrella chart. Turn services on with `<svc>.enabled` |

```bash
helm dependency build deploy/helm/sqs
helm install sqs deploy/helm/sqs --set secret.serverSecret=$(openssl rand -hex 32)

helm dependency build deploy/helm/openaws
helm install openaws deploy/helm/openaws \
  --set ssm.enabled=true --set ssm.secret.serverSecret=$(openssl rand -hex 32) \
  --set sqs.enabled=true --set sqs.secret.serverSecret=$(openssl rand -hex 32)
```

To enforce OpenIAM on every service, install it with the umbrella chart. Services then call
`http://openaws-iam:9380` with the shared token:

```bash
helm install openaws deploy/helm/openaws \
  --set global.openaws.token.value=$(openssl rand -hex 32) \
  --set iam.enabled=true --set iam.secret.serverSecret=$(openssl rand -hex 32) \
  --set global.openaws.iamEnabled=true \
  --set sqs.enabled=true --set sqs.secret.serverSecret=$(openssl rand -hex 32)
```

## Uniform values

Every service chart has the same values layout:

| Key | Meaning |
|-----|---------|
| `image.{repository,tag,pullPolicy}` | Image, which defaults to `ghcr.io/tguidoux/openaws/<svc>-server:<appVersion>` |
| `service.{type,annotations,ports.{api,ui,metrics},exposeUI}` | Kubernetes Service. The `ui` port is only on the Service when the service registers with a console (which proxies the UI) or `exposeUI: true` |
| `secret.serverSecret` / `secret.existingSecret` | Server secret, injected as `<SVC>__SERVERSECRET`. One of the two is required |
| `persistence.{enabled,existingClaim,storageClass,size,mountPath,accessModes}` | Data volume, needed for sqlite and badger storage |
| `ingress.{enabled,className,annotations,hosts[].{host,port,paths},tls,allowUI}` | Ingress. `port` is `api` (the default) or `ui`; `ui` requires `allowUI: true` (and `service.exposeUI`, `networkPolicy.ui.from` for the controller) |
| `config` | **The server `config.yaml`**, rendered verbatim. It uses the same schema as `apps/go/<svc>/server/config.yaml`. `config.<svc>.nodeAddress` defaults to the in-cluster service address |
| `networkPolicy.{enabled,ingress.{allowAll,rules},ui.from,egress}` | **On by default.** The API, metrics, health and extra ports are open; the UI port only accepts the openaws console pods (`app.kubernetes.io/name: console`) and the peers in `ui.from`. `ingress.allowAll: true` opens every port |
| `autoscaling`, `podDisruptionBudget`, `serviceMonitor` | Optional resources |
| `resources`, `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, probes, `podSecurityContext`, `securityContext` | Pod settings |
| `extraEnv`, `extraEnvFrom`, `extraVolumes`, `extraVolumeMounts` | Escape hatches. Any config value can also be overridden with a `SECTION__KEY` env var |
| `openaws.{token,console,iam}` | openaws integration: shared token Secret, console URL, OpenIAM URL (`openaws.iam.url` → `OPENAWS__IAM__URL`). The umbrella chart fills them from `global.openaws` |
| `extraPorts` | Additional container + Service ports (`name`, `port`, `protocol`, optional `containerPort`, `service: false` for pod-only), e.g. cloudwatch's OTLP/gRPC 4317/TCP and DogStatsD 8125/UDP |

Container ports come from `config.server.port`, `config.ui.port`, `config.metrics.port` and `config.health.port`.
The config is mounted at `/etc/openaws/config.yaml`, and `CONFIG_PATH` points to it.

## Migrating from the openssm / opensqs charts

| Old value | New value |
|-----------|-----------|
| `openssm.*` / `opensqs.*` (server settings) | `config.*` (same names as the server config file) |
| `openssm.host`, `openssm.port`, `openssm.tls.*` | `config.server.{host,port,tls}` |
| `openssm.ssm.*` / `opensqs.sqs.*` | `config.ssm.*` / `config.sqs.*` |
| `openssm.ssm.serverSecret` / `opensqs.sqs.serverSecret` | `secret.serverSecret` |
| `existingSecret` | `secret.existingSecret` |
| `openssm.logLevel` | `config.log.level` |
| `openssm.health/ui/metrics.*` | `config.health/ui/metrics.*` |
| `service.port` / `service.uiPort` / `service.metricsPort` | `service.ports.api` / `.ui` / `.metrics` |
| chart names `openssm` / `opensqs` | `ssm` / `sqs`. Resource names change from `<release>-openssm` to `<release>-ssm` |
| SQS container port name `sqs` | `api` |

## Adding a chart for a new service

1. Copy `deploy/helm/sqs` to `deploy/helm/<svc>`. Rename the chart, and set `config:` to the new server's config.yaml and `service.ports`/`image.repository` to the new service's values.
2. Add the service as a dependency of `deploy/helm/openaws`, and add it to `SERVICES` in `deploy/helm/test.sh`.
3. Run `deploy/helm/test.sh`. Use `BOOT=1` to also start the server with the chart-rendered config.
