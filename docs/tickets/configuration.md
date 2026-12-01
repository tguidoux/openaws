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
  port: 9350      # HTTP listen port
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
  nodeAddress: "localhost:9350" # external address shown in the UI export commands
  storageType: "memory"     # tickets data + credentials: memory | sqlite | badger | postgres
  sqlitePath: "/tmp/tickets.db"     # storageType: sqlite
  badgerPath: "/tmp/tickets-badger" # storageType: badger
  postgresDsn: ""                   # storageType: postgres (set with TICKETS__POSTGRESDSN)
  serverSecret: "..."       # set with TICKETS__SERVERSECRET in production
  startup:                  # workspaces created at boot (skipped when the URL key exists)
    - name: "Acme"
      urlKey: "acme"
      members:              # created in order; every member joins every startup team
        - email: "admin@example.com"
          displayName: "Local Admin"
          role: "ADMIN"                     # ADMIN | MEMBER | GUEST
          principal: "AKIAIOSFODNN7EXAMPLE" # API calls signed with this key act as the member
      teams:
        - key: "ENG"
          name: "Engineering"
```

Memory storage loses everything on restart. With sqlite or badger, run one replica with a
persistent volume; with postgres, several replicas can share the database (webhook deliveries may
then be attempted by more than one replica).

### Events (`events`)

```yaml
events:
  enabled: true              # deliver webhook events (they are always recorded)
  maxAttempts: 8             # attempts per delivery before FAILED
  timeoutSeconds: 10         # per attempt
  allowPrivateTargets: false # allow loopback/private webhook URLs (keep false in production)
```

See [events.md](events.md).

### Request logging and rate limiting

```yaml
requestLogging:
  enabled: true
rateLimit:
  enabled: false
  requestsPerSecond: 1000
  burst: 100
  perAction: false   # true: one bucket per action (X-Amz-Target)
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
  port: 9351
  allowedHosts: []     # e.g. ["tickets", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9352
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

### openaws integration (`openaws`)

```yaml
openaws:
  token: ""          # OPENAWS__TOKEN: enables /openaws/admin/v1/ (manage credentials without the UI) and console registration
  console:
    url: ""          # OPENAWS__CONSOLE__URL: register with the openaws console
    apiUrl: ""       # how the console reaches this API (default http://<tickets.nodeAddress>)
    uiUrl: ""        # how the console reaches this UI (default http://localhost:<ui.port>)
    publicUrl: ""    # endpoint shown to users (default http://<tickets.nodeAddress>)
  iam:
    url: ""          # OPENAWS__IAM__URL: enforce OpenIAM (authentication + tickets:<Action> authorization)
    cacheSeconds: 30 # OPENAWS__IAM__CACHESECONDS
```

With `openaws.iam.url` set, access keys are authenticated by [OpenIAM](../iam/README.md) instead of the local
credential store, and every request is authorized against IAM policies. See the
[actions and resources](../iam/api-reference.md#service-actions-and-resources) of this service.

See [docs/console.md](../console.md).
