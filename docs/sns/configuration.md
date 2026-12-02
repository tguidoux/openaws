# Configuration

This document describes the OpenSNS server configuration file
(`apps/go/sns/server/config.yaml`).

Configuration is loaded by `pkgs/v1/common/config`: the path comes from the `CONFIG_PATH`
environment variable, falling back to `config.yaml` next to the binary. Any value can be
overridden with a `SECTION__KEY` environment variable (e.g. `SNS__SERVERSECRET`
overrides `sns.serverSecret`).

## Structure

### Server (`server`)

```yaml
server:
  host: "0.0.0.0"   # HTTP listen address
  port: 9420      # HTTP listen port
  tls:                # optional HTTPS (pkgs/v1/server/tls)
    enabled: false
    certFile: ""
    keyFile: ""
```

### Service section (`sns`)

```yaml
sns:
  region: "us-east-1"       # AWS region used in ARNs and SigV4 scope
  accountId: "123456789012" # AWS account ID used in ARNs
  nodeAddress: "localhost:9420" # external address shown in the UI export commands
  storageType: "memory"     # memory | sqlite | badger | postgres (domain data, delivery queue, credentials)
  sqlitePath: "/tmp/sns.db"
  badgerPath: "/tmp/sns-badger"
  postgresDsn: ""           # set with SNS__POSTGRESDSN
  serverSecret: "..."       # set with SNS__SERVERSECRET in production
  publicUrl: ""             # base URL subscribers use (SubscribeURL, UnsubscribeURL, SigningCertURL)
  corsAllowedOrigins: []    # browser origins allowed on the device API (Flutter web); empty = any
```

`serverSecret` encrypts the platform application credentials (FCM service account keys, APNs `.p8` keys,
VAPID private keys) and the message signing key at rest (AES-256-GCM). Keep it stable: with another secret,
stored credentials can no longer be decrypted and deliveries fail.

`publicUrl` defaults to `http(s)://<nodeAddress>`. Set it to the public URL (ingress) of the API: HTTP/S
subscribers visit `<publicUrl>/?Action=ConfirmSubscription&...` to confirm, email footers link to
`<publicUrl>/?Action=Unsubscribe&...`, and signed messages reference `<publicUrl>/opensns/v1/signing-cert.pem`.

### Delivery pipeline (`sns.delivery`)

```yaml
sns:
  delivery:
    workers: 16               # concurrent deliveries
    maxAttempts: 10           # attempts before a message is dead-lettered or dropped
    retryBaseDelaySeconds: 1  # first retry delay, doubled per attempt...
    retryMaxDelaySeconds: 300 # ...up to this cap
    logSize: 1000             # delivery log records kept (UI + /opensns/v1/deliveries)
```

Every delivery is stored in the kv store before `Publish` returns, so pending deliveries survive restarts
(with a persistent `storageType`). HTTP/S subscriptions use `numRetries` from their (or the topic's)
`DeliveryPolicy` instead of `maxAttempts`. Permanent errors (invalid device token, 4xx from a push service,
missing queue) are not retried. After the last attempt, messages go to the subscription's `RedrivePolicy`
dead-letter queue (an SQS queue) when it has one.

### Delivery providers (`sns.providers`)

Mobile push providers (FCM, APNs, Web Push) need no configuration: their credentials are stored in each
platform application (see [mobile-push.md](mobile-push.md)). The other protocols are configured here.

```yaml
sns:
  providers:
    http:
      allowPrivateNetworks: false # allow subscriptions to loopback/private IPs (development only)
      timeoutSeconds: 15
    sqs:
      endpoint: ""                # OpenSQS URL (http://sqs:9324) or empty for AWS SQS
      accessKeyId: ""             # signs SendMessage (SigV4); empty sends unsigned requests
      secretAccessKey: ""         # SNS__PROVIDERS__SQS__SECRETACCESSKEY
    email:
      host: ""                    # SMTP host; email/email-json deliveries fail without it
      port: 587
      username: ""
      password: ""                # SNS__PROVIDERS__EMAIL__PASSWORD
      from: "OpenSNS <no-reply@example.com>"
      tls: "starttls"             # starttls | tls (implicit, port 465) | none
    sms:
      type: ""                    # log (server log) | twilio | "" (SMS deliveries fail)
      twilio:
        accountSid: ""
        authToken: ""             # SNS__PROVIDERS__SMS__TWILIO__AUTHTOKEN
        from: "+15550000000"      # or messagingServiceSid
        messagingServiceSid: ""
    fake:
      enabled: true               # FAKE platform: notifications land in the UI test inbox
      capture: false              # capture every delivery (all protocols) instead of sending it
```

| Setting | Notes |
|---------|-------|
| `http.allowPrivateNetworks` | Off by default outside the local config: delivery to loopback, private, link-local and multicast addresses is refused (checked on the resolved IP), so anyone allowed to `Subscribe` cannot make OpenSNS call internal services. Redirects are never followed. Also applies to Web Push endpoints. |
| `sqs.endpoint` | Deliveries call `SendMessage` (AWS JSON 1.0) on `<endpoint>/<account>/<queue>` derived from the queue ARN. With raw delivery, message attributes become SQS message attributes. |
| `fake.capture` | Useful for end-to-end tests of your backend: nothing leaves OpenSNS, every message is visible in the UI. |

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
  port: 9421
  allowedHosts: []     # e.g. ["sns", "localhost"]; empty = any Host
```

The UI requires a sign-in (an access key; see
[server-components.md](../server-components.md#ui-sign-in)). `allowedHosts` (env `UI__ALLOWEDHOSTS=a,b`) restricts the
`Host` names the UI answers to; set it when browsers can reach the UI, to defeat DNS rebinding.

### Metrics (`metrics`)

```yaml
metrics:
  enabled: true
  port: 9422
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

When enabled (the default), every API request must carry a valid AWS Signature Version 4
`Authorization` header signed with a credential from the credential store, exactly like the real AWS
service. Exceptions: the device API (`/opensns/v1/device/...`, authenticated by app keys), the signing
certificate, and the unsigned `ConfirmSubscription` / `Unsubscribe` GET links sent to subscribers
(authorized by their confirmation token or unsubscribe signature, like AWS). Create credentials in the web UI (`/credentials`) or seed them with `initialCredentials`.
Verification uses the shared middleware in `pkgs/v1/server/middleware` (see
[docs/server-components.md](../server-components.md)).
