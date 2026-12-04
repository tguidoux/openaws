# Configuration

This document describes the OpenCloudWatch server configuration file
(`apps/go/cloudwatch/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `CLOUDWATCH__SERVERSECRET`
overrides `cloudwatch.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9340      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`cloudwatch`)

```yaml
cloudwatch:
  region: "us-east-1"       # region required in the SigV4 credential scope
  accountId: "123456789012" # default account: unauthenticated requests, StatsD, seeded keys
  nodeAddress: "localhost:9340" # external address shown in the UI and to the console
  storageType: "sqlite"     # metrics + credentials: memory | sqlite | badger | postgres
  sqlitePath: "/tmp/opencloudwatch.db"
  badgerPath: "/data/badger"
  postgresDsn: ""           # e.g. postgres://user:pass@host:5432/db?sslmode=disable (use CLOUDWATCH__POSTGRESDSN)
  serverSecret: "..."       # set with CLOUDWATCH__SERVERSECRET in production
```

Metrics are partitioned by account: requests signed (or intake requests authenticated) with a credential use that
credential's `accountId`; unauthenticated requests use `cloudwatch.accountId`.

### Log (`log`)

```yaml
log:
  level: "info"   # debug | info | warn | error
```

### Health (`health`)

```yaml
health:
  port: 8001   # health check server port (non-local environments only)
```

### UI (`ui`)

```yaml
ui:
  enabled: true
  port: 9341
  allowedHosts: []     # e.g. ["cloudwatch", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9342
```

### Environment

```yaml
environment: "local"   # local | staging | prod
```

The health check server starts in every non-local environment on `health.port` (default 8001).

### Request logging and rate limiting

```yaml
requestLogging:
  enabled: true      # structured access log with request IDs
rateLimit:
  enabled: false     # global token bucket on the API port
  requestsPerSecond: 1000
  burst: 100
```

### Auth (`auth`)

```yaml
auth:
  enabled: true
  initialCredentials:            # optional, imported at startup (existing keys are skipped)
    - label: "local"
      accessKeyId: "AKIA..."
      secretAccessKey: "..."
```

When enabled (the default), every CloudWatch API request must carry a valid AWS Signature Version 4
`Authorization` header (signing name `monitoring`) signed with a credential from the credential store, exactly like
the real AWS service. `initialCredentials[].accountId` sets the account of a seeded key (default
`cloudwatch.accountId`). Create credentials in the web UI (`/credentials`) or seed them with `initialCredentials`.
Verification uses the shared middleware in `pkgs/v1/server/middleware` (see
[docs/server-components.md](../server-components.md)).

### Retention (`retention`)

```yaml
retention:
  rawHours: 24                    # 1-second buckets
  minuteDays: 15                  # 1-minute rollups
  hourDays: 63                    # 1-hour rollups
  compactionIntervalSeconds: 600  # how often expired chunks are deleted
```

`0` means the default. Data older than `hourDays` is dropped at ingest. See [architecture.md](architecture.md#storage).

### Intakes (`intake`)

```yaml
intake:
  requireApiKey: true          # default: auth.enabled
  acceptAccessKeyId: false     # also accept a bare access key ID as the API key (not secret!)
  maxBodyBytes: 10485760       # compressed body limit
  maxDecompressedBytes: 67108864
  datadog:
    enabled: true
    namespace: "Datadog"
  otlp:
    enabled: true              # OTLP/HTTP on /v1/metrics
    namespace: "OTLP"          # + "/<service.name>"
    resourceAttributes: []     # resource attributes kept as dimensions (default list in intake.md)
    grpc:
      enabled: true
      port: 4317
      tls: { enabled: false, certFile: "", keyFile: "" }
  remoteWrite:
    enabled: true
    namespace: "Prometheus"
  statsd:
    enabled: true
    port: 8125
    namespace: "StatsD"
    flushIntervalSeconds: 10
    accountId: ""              # default cloudwatch.accountId
```

The HTTP intakes listen on `server.host:server.port`; OTLP/gRPC and StatsD listen on `server.host` and their own port.
See [intake.md](intake.md).

### Prometheus query API (`prometheus`)

```yaml
prometheus:
  enabled: true
  lookbackSeconds: 300      # instant-vector lookback
  queryTimeoutSeconds: 120
```

### Alarms (`alarms`)

```yaml
alarms:
  evaluationEnabled: true         # evaluate alarms in the background (false: only SetAlarmState changes states)
  evaluationIntervalSeconds: 60   # how often every alarm is evaluated
```

Each evaluation reads the last `EvaluationPeriods` complete periods of the alarm metric (or metric math expression)
and applies `DatapointsToAlarm` and `TreatMissingData`. Alarm actions are recorded in the alarm history, never
delivered.

## Environment overrides

Every key can be set with `SECTION__KEY` (upper case, nested sections joined with `__`), for example
`CLOUDWATCH__STORAGETYPE=postgres`, `CLOUDWATCH__POSTGRESDSN=...`, `INTAKE__STATSD__PORT=9125`,
`RETENTION__RAWHOURS=6`.

### OpenIAM (`openaws.iam`)

```yaml
openaws:
  iam:
    url: ""          # OPENAWS__IAM__URL: enforce OpenIAM (authentication + cloudwatch:<Action> authorization)
    cacheSeconds: 30 # OPENAWS__IAM__CACHESECONDS
```

With `openaws.iam.url` set, access keys are authenticated by [OpenIAM](../iam/README.md) instead of the local
credential store, and every request is authorized against IAM policies. See the
[actions and resources](../iam/api-reference.md#service-actions-and-resources) of this service.

With OpenIAM, the intakes (Datadog, OTLP, remote_write) and the Prometheus query API accept keys as
`<accessKeyId>:<secretAccessKey>` (remote_write and Prometheus also accept basic auth with the key ID
and secret), plus `X-Amz-Security-Token` for temporary credentials, and SigV4-signed requests (signing service
`monitoring` or `aps`, long-term or temporary credentials, e.g. IRSA). Writes need `cloudwatch:PutMetricData`, the
Prometheus query API `cloudwatch:GetMetricData`. StatsD over UDP stays unauthenticated.
