# Configuration

This document describes the OpenTickets server configuration file
(`apps/go/tickets/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `TICKETS__SERVERSECRET`
overrides `tickets.serverSecret`).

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

### Service section (`tickets`)

```yaml
tickets:
  region: "us-east-1"       # AWS region used in ARNs and SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9340" # external address shown in the UI export commands
  storageType: "memory"     # credential store: memory | sqlite
  sqlitePath: "/tmp/tickets.db"
  serverSecret: "..."       # set with TICKETS__SERVERSECRET in production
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
  port: 9341
```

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
