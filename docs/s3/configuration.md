# Configuration

This document describes the OpenS3 server configuration file
(`apps/go/s3/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `S3__SERVERSECRET`
overrides `s3.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9410      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`s3`)

```yaml
s3:
  region: "us-east-1"       # AWS region used in ARNs and SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9410" # external address shown in the UI export commands
  storageType: "memory"     # memory | sqlite | badger | postgres (domain data + credentials)
  sqlitePath: "/tmp/s3.db"
  badgerPath: "/tmp/s3-badger"
  postgresDsn: ""           # set with S3__POSTGRESDSN
  serverSecret: "..."       # set with S3__SERVERSECRET in production
  dataStorage:              # where object bodies live (metadata is in storageType)
    type: "memory"          # memory | filesystem (default: memory with storageType=memory, filesystem otherwise)
    path: "/data/s3-objects"
  baseDomains: []           # virtual-hosted style: <bucket>.<domain> (e.g. ["s3.localhost"])
  maxObjectSizeBytes: 0     # largest PutObject / UploadPart body (0 = 5 GiB, the AWS limit)
  multipartUploadTtlHours: 168  # abort multipart uploads older than this
  gcIntervalSeconds: 3600   # sweep unreferenced bodies + expire uploads (negative disables)
  initialBuckets:           # created at startup when missing
    - name: "local-bucket"
      versioning: ""        # "" | Enabled | Suspended
  anonymousAccess: true     # unsigned requests authorized by public bucket policies (S3__ANONYMOUSACCESS)
```

**Storage layout.** Bucket, object, version and multipart metadata live in the shared kv store
(`storageType`), next to the credentials. Object bodies are written once to the data store
(`dataStorage`) under random IDs, so overwrites and deletes never modify a body in place. A
crash between the body write and the metadata commit leaves an unreferenced body, which the
background GC removes after two consecutive runs. For persistent deployments use
`storageType: sqlite|badger|postgres` with `dataStorage.type: filesystem` on a persistent volume
(the `values.prod.yaml` of the Helm chart does this).

**Addressing.** Path-style requests (`http://host:9410/<bucket>/<key>`) always work. Set
`baseDomains` and a wildcard DNS entry to also accept virtual-hosted-style requests
(`http://<bucket>.s3.example.com/<key>`).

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
  port: 9411
  allowedHosts: []     # e.g. ["s3", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9412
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

**Anonymous access (`s3.anonymousAccess`, default `true`).** Like AWS public buckets, a request without any
credentials (no `Authorization` header, no presigned-URL parameters, no `X-Amz-Security-Token`) is evaluated as
the anonymous principal instead of being rejected. Only bucket policy statements with `"Principal": "*"` (or
`{"AWS": "*"}`) can allow it; an explicit `Deny` wins, identity-based policies never apply, and bucket
administration (`CreateBucket`, `DeleteBucket`, `ListBuckets`, bucket policy, ACLs, versioning, tagging, CORS
and the S3 Control tagging operations) is always denied. Without such a policy unsigned requests get
`403 AccessDenied`, so enabling it changes nothing for private buckets. Signed requests are verified exactly as
before. `GetObject`/`HeadObject` of a missing key returns `403 AccessDenied` unless the policy also grants
`s3:ListBucket` to `*`, in which case it returns `404 NoSuchKey` (AWS behaviour, used by reverse proxies for
SPA fallbacks). Set `anonymousAccess: false` (env `S3__ANONYMOUSACCESS=false`) to reject every unsigned request
with `MissingAuthenticationToken`. The web UI is a separate server and always requires a sign-in.

```json
{"Version": "2012-10-17", "Statement": [{"Effect": "Allow", "Principal": "*",
  "Action": "s3:GetObject", "Resource": "arn:aws:s3:::my-site/*"}]}
```
