# Configuration

This document describes the OpenECR server configuration file
(`apps/go/ecr/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `ECR__SERVERSECRET`
overrides `ecr.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9400      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`ecr`)

```yaml
ecr:
  region: "us-east-1"       # AWS region used in ARNs and SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9400" # external registry address: repositoryUri = <nodeAddress>/<repo>
  storageType: "memory"     # memory | sqlite | badger | postgres (domain data + credentials)
  sqlitePath: "/tmp/ecr.db"
  badgerPath: "/tmp/ecr-badger"
  postgresDsn: ""           # set with ECR__POSTGRESDSN
  serverSecret: "..."       # set with ECR__SERVERSECRET in production
  authTokenTtlHours: 12     # how long an ECR authorization token is valid
  blobStorage:              # where image blobs (layers, configs) live
    type: "memory"          # memory | filesystem | s3
    path: "/data/ecr-blobs" # filesystem backend directory
    s3:                     # any S3-compatible endpoint (AWS S3, MinIO, ...)
      endpoint: "http://minio:9000"
      bucket: "ecr-blobs"
      region: "us-east-1"
      prefix: "ecr/"
      accessKeyId: ""       # empty uses the default AWS credential chain
      secretAccessKey: ""
      usePathStyle: true    # required by MinIO and most self-hosted stores
  gc:                       # background blob garbage collector
    enabled: true
    intervalSeconds: 3600
    gracePeriodSeconds: 3600
  lifecycleIntervalSeconds: 300  # how often lifecycle policies are applied (0 = off)
  maxUploadSizeBytes: 0     # bound a single blob upload (0 = unlimited)
  pullThrough:              # upstream registry credentials, keyed by rule prefix
    upstreams:
      docker-hub:
        url: "https://registry-1.docker.io"
        username: ""
        password: ""
```

`nodeAddress` builds the repository URI shown by `DescribeRepositories`
(`<nodeAddress>/<repo>`, the equivalent of `<account>.dkr.ecr.<region>.amazonaws.com/<repo>`)
and the `proxyEndpoint` of `GetAuthorizationToken`.

The blob store defaults to `memory` when `storageType` is `memory` and no `blobStorage.type`
is set, and to `filesystem` (`/data/ecr-blobs`) otherwise. Blobs are content-addressed by
digest and shared across repositories (cross-repo mount); unreferenced blobs are removed by
the background GC.

### Startup repositories (`startup`)

```yaml
startup:
  repositories:             # created at startup when missing (by name)
    - name: "demo"
      imageTagMutability: "MUTABLE"   # MUTABLE | IMMUTABLE
      scanOnPush: false
      tags:
        team: "platform"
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
  port: 9401
  allowedHosts: []     # e.g. ["ecr", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9402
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
