# Configuration

This document describes the OpenIAM server configuration file
(`apps/go/iam/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `IAM__SERVERSECRET`
overrides `iam.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9380      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`iam`)

```yaml
iam:
  region: "us-east-1"       # AWS region used in ARNs and SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9380" # external address shown in the UI export commands
  storageType: "memory"     # memory | sqlite | badger | postgres (domain data + credentials)
  sqlitePath: "/tmp/iam.db"
  badgerPath: "/tmp/iam-badger"
  postgresDsn: ""           # set with IAM__POSTGRESDSN
  serverSecret: "..."       # set with IAM__SERVERSECRET in production
```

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
  port: 9381
  allowedHosts: []     # e.g. ["iam", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9382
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
  enabled: false
  requestsPerSecond: 1000
  burst: 100
  perAction: false   # true: one bucket per action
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

When enabled (the default), every IAM and STS request must be signed with AWS Signature Version 4 (the
credential scope service is `iam` or `sts`), exactly like AWS. Valid keys are:

- **root access keys**: the credential store (`initialCredentials`, the UI's *Root access keys* page (root sign-in only),
  the console onboarding and the admin API). Root is allowed everything in the account.
- **IAM user access keys** (`CreateAccessKey`), limited by the user's policies.
- **temporary credentials** from STS (`AssumeRole`, `GetSessionToken`, `GetFederationToken`), sent
  with `X-Amz-Security-Token`.

Every IAM action is authorized as `iam:<Action>` on the target entity ARN. `GetCallerIdentity` needs
no permission, as on AWS. With `auth.enabled: false`, requests run as root (development only).

### Startup entities (`startup`)

```yaml
startup:
  policies:                      # customer managed policies
    - name: orders-queue
      path: "/"
      description: "Send to the orders queues"
      document: |
        {"Version": "2012-10-17", "Statement": [{"Effect": "Allow",
          "Action": "sqs:*", "Resource": "arn:aws:sqs:*:*:orders*"}]}
  groups:
    - name: developers
      policies: [ReadOnlyAccess, orders-queue]   # AWS managed names, startup policy names or ARNs
  users:
    - name: ci
      groups: [developers]
      policies: [AmazonSQSFullAccess]
      accessKeys:                                # imported (existing keys are skipped)
        - accessKeyId: "AKIAEXAMPLECI0000001"
          secretAccessKey: "..."
  roles:
    - name: deployer
      trustPolicy: |
        {"Version": "2012-10-17", "Statement": [{"Effect": "Allow",
          "Principal": {"AWS": "arn:aws:iam::123456789012:root"}, "Action": "sts:AssumeRole"}]}
      policies: [PowerUserAccess]
```

Entities that exist already are kept, so seeding is idempotent and works with persistent storage.

### openaws integration (`openaws`)

```yaml
openaws:
  token: ""                     # OPENAWS__TOKEN: shared with every service
  console:
    url: ""                     # register with the console
```

With a token, OpenIAM serves the internal API (`/openaws/iam/v1/signing-key` and
`/openaws/iam/v1/authenticate`, bearer token) that the other services call. Without a token that API
answers 404, so OpenIAM never hands out signing keys to anyone without the token.

## Enabling OpenIAM on the other services

Every service has the same `openaws.iam` section (see [docs/console.md](../console.md)):

```yaml
openaws:
  token: ""                       # OPENAWS__TOKEN (the same token as OpenIAM)
  iam:
    url: "http://iam:9380"        # OPENAWS__IAM__URL: enables OpenIAM enforcement
    cacheSeconds: 30              # OPENAWS__IAM__CACHESECONDS: identity cache (negative = off)
```

With `openaws.iam.url` set and `auth.enabled: true`:

- access keys are authenticated by OpenIAM (the service's own credential store is not used);
- every request is authorized as `<service>:<Action>` on the resource ARNs (see the
  [API reference](api-reference.md#service-actions-and-resources));
- CloudWatch intakes (Datadog, OTLP, remote_write, Prometheus API) take `<accessKeyId>:<secretAccessKey>`
  keys (or remote_write basic auth, plus `X-Amz-Security-Token` for temporary credentials) or SigV4
  (`monitoring` / `aps`) and require `cloudwatch:PutMetricData` (the Prometheus API
  `cloudwatch:GetMetricData`). StatsD (UDP) stays unauthenticated, as before.

Helm: set `global.openaws.iamEnabled=true` with `iam.enabled=true` in the umbrella chart, or
`openaws.iam.url` in a single service chart. Compose: `OPENAWS_IAM_URL=http://iam:9380`.
