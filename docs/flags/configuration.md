# Configuration

This document describes the OpenFlags server configuration file
(`apps/go/flags/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `FLAGS__SERVERSECRET`
overrides `flags.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9370      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`flags`)

```yaml
flags:
  region: "us-east-1"       # AWS region used in ARNs and the SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9370" # external address shown in the UI and examples
  storageType: "memory"     # flags + credentials: memory | sqlite | badger | postgres
  sqlitePath: "/tmp/flags.db"       # storageType sqlite
  badgerPath: "/tmp/flags-badger"   # storageType badger
  postgresDsn: ""                   # storageType postgres (FLAGS__POSTGRESDSN)
  serverSecret: "..."       # signs AppConfigData tokens; set with FLAGS__SERVERSECRET
  pollIntervalSeconds: 60   # NextPollIntervalInSeconds returned to AppConfigData clients
  deploymentTickSeconds: 5  # how often gradual deployments advance
  auditRetention: 10000     # audit events kept
  corsAllowedOrigins: []    # browser origins allowed on the SDK endpoints (empty = any)
```

Storage uses the shared kv store (`pkgs/v1/common/kv`): `memory` loses everything on restart; `sqlite`
and `badger` need a persistent volume; `postgres` lets several replicas share state (gradual deployments
are advanced by every replica, which is safe because transitions are transactional). Changing
`serverSecret` invalidates every AppConfigData token: clients start a new session.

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
  port: 9371
  allowedHosts: []     # e.g. ["flags", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9372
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

When enabled (the default), every API request must carry a valid AWS Signature Version 4
`Authorization` header signed with a credential from the credential store, exactly like the real AWS
service. The signing name is `appconfig` for both AppConfig and AppConfigData (the AWS SDKs do this
automatically). The SDK endpoints (`/openflags/v1/sdk/`, `/api/features/`) use SDK keys instead. Create credentials in the web UI (`/credentials`) or seed them with `initialCredentials`.
Verification uses the shared middleware in `pkgs/v1/server/middleware` (see
[docs/server-components.md](../server-components.md)).

### Startup resources (`startup`)

```yaml
startup:
  applications:
    - name: "demo"
      description: "Demo application"
      environments: ["dev", "prod"]
      profiles:
        - name: "flags"
          flags:
            new_checkout:
              name: "New checkout"
              enabled: false
            checkout_limit:
              enabled: true
              attributes: {max: 3}
```

Creates missing applications, environments and feature flag profiles at startup (matched by name;
existing resources are never modified). A newly created profile gets its flags as version 1, deployed to
every listed environment with `OpenFlags.Instant`. Useful for local development, demos and tests.

### OpenIAM (`openaws.iam`)

```yaml
openaws:
  iam:
    url: ""          # OPENAWS__IAM__URL: enforce OpenIAM (authentication + appconfig:<Action> authorization)
    cacheSeconds: 30 # OPENAWS__IAM__CACHESECONDS
```

With `openaws.iam.url` set, access keys are authenticated by [OpenIAM](../iam/README.md) instead of the local
credential store, and every request is authorized against IAM policies. See the
[actions and resources](../iam/api-reference.md#service-actions-and-resources) of this service.
