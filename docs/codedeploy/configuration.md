# Configuration

This document describes the OpenCodeDeploy server configuration file
(`apps/go/codedeploy/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `CODEDEPLOY__SERVERSECRET`
overrides `codedeploy.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9390      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`codedeploy`)

```yaml
codedeploy:
  region: "us-east-1"       # AWS region used in ARNs and SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9390" # external address shown in the UI export commands
  storageType: "memory"     # memory | sqlite | badger | postgres (domain data + credentials)
  sqlitePath: "/tmp/codedeploy.db"
  badgerPath: "/tmp/codedeploy-badger"
  postgresDsn: ""           # set with CODEDEPLOY__POSTGRESDSN
  serverSecret: "..."       # set with CODEDEPLOY__SERVERSECRET in production
  deploymentTickSeconds: 5 # how often deployments advance and hook/approval timeouts are checked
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
  port: 9391
  allowedHosts: []     # e.g. ["codedeploy", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9392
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
  perAction: false   # true: one bucket per action (X-Amz-Target)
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

When enabled (the default), every API request must carry a valid AWS Signature Version 4
`Authorization` header signed with a credential from the credential store, exactly like the real AWS
service. Create credentials in the web UI (`/credentials`) or seed them with `initialCredentials`.
Verification uses the shared middleware in `pkgs/v1/server/middleware` (see
[docs/server-components.md](../server-components.md)).
