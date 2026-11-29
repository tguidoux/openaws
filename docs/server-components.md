# Shared server components (`pkgs/v1/server`)

Every openaws server (`apps/go/<svc>/server`) is built from the same plumbing. A service only adds what is
specific to it: its AWS actions and wire protocol, its own metrics, and its own UI pages.

| Package | Provides | Used for |
|---------|----------|----------|
| [`serverbase`](../pkgs/v1/server/serverbase) | `serverbase.New(port, handler, tlsCfg, read, write, idle)`: HTTP server with `Start` and graceful `Shutdown` | The base of every listener below |
| [`health`](../pkgs/v1/server/health) | `health.NewServer(port, tlsCfg)`: `/health` endpoint | Kubernetes probes (port `8001`) |
| [`metrics`](../pkgs/v1/server/metrics) | `metrics.NewServer(port, tlsCfg)` serves the default Prometheus registry. `NewServerForRegistry` takes a custom handler | Metrics port. Service-specific collectors live in `apps/go/<svc>/server/metrics` and register on the default registry |
| [`tls`](../pkgs/v1/server/tls) | `tls.Config{Enabled, CertFile, KeyFile}` and `LoadFromConfig` / `LoadTLSConfig` | Optional TLS on every listener |
| [`middleware`](../pkgs/v1/server/middleware) | `Middleware`, `Chain`, `RequestLogger`, `GlobalRateLimiter`, `PerKeyRateLimiter` (`PerActionRateLimiter`, `PerQueueRateLimiter`), `Auth(AuthOptions)` | API request pipeline |
| [`admin`](../pkgs/v1/server/admin) | Token-protected credentials API at `/openaws/admin/v1/`, plus a Go `Client` | Manage access keys without any UI (CLI, console) |
| [`console`](../pkgs/v1/server/console) | `console.Setup(cfg.OpenAWS, svc, apiHandler, log)`: mounts the admin API and registers with the console (heartbeat) | Optional console integration (see [console.md](console.md)) |
| [`ui`](../pkgs/v1/server/ui) | Shared layout, CSS/JS (`StaticFS`), credentials page (`NewCredentialHandler`), metrics page (`MetricRoutes`), `ParsePages`, `NewServer` (with security headers and CSRF protection) | Web UI |

## SigV4 authentication

`middleware.Auth` holds a single SigV4 implementation. Each service passes in its wire format and policy, so
AWS clients see exactly the same responses as before the code was shared:

```go
middleware.Auth(middleware.AuthOptions{
    CredStore:         credStore,         // pkgs/v1/common/credentials; nil disables auth
    Service:           "ssm",             // must match the SigV4 credential scope
    ExpectedRegion:    region,
    ExemptPrefixes:    []string{"/agent/", "/v1/data-channel/"}, // authenticated by other means
    WriteError:        writeAuthError,    // service wire format
    StrictSigV4Checks: true,              // clock skew, scope date, signed host/date/target
    WithCredential:    addCallerToContext,
    Log:               log,
})
```

| Option | ssm | sqs | flags |
|--------|-----|-----|-------|
| `Service` | `ssm` | `sqs` | `appconfig` (AppConfig and AppConfigData share it) |
| `WriteError` | AWS JSON 1.1, HTTP 400 (`{"__type": ...}`) | Query XML `<ErrorResponse>`, HTTP 403 | restJson1 (`X-Amzn-ErrorType` header), HTTP 403 |
| `AllowLegacyQueryAuth` | no | yes (`AWSAccessKeyId` / `AWSSecretAccessKey`, used by awslocal and older SDKs) | no |
| `StrictSigV4Checks` | yes | no | yes |
| `EscapedPathSigning` | no | no | yes (restJson1: ARNs travel URL-encoded in paths) |
| `ExemptPrefixes` | `/agent/`, `/v1/data-channel/` | none | `/openflags/v1/sdk/`, `/api/features/` (SDK keys) |
| `WithCredential` | stores `types.Caller` (`LastModifiedUser`, session owner) | none | records the access key as the audit actor |

`EscapedPathSigning` builds the canonical URI from the escaped request path, URI-encoded once more, which is
how AWS SDKs sign REST services other than S3. Enable it for any restJson1/restXml service whose paths can
contain reserved characters.

The wiring lives in [`apps/go/ssm/server/auth_middleware.go`](../apps/go/ssm/server/auth_middleware.go),
[`apps/go/sqs/server/auth_middleware.go`](../apps/go/sqs/server/auth_middleware.go) and
[`apps/go/flags/server/auth_middleware.go`](../apps/go/flags/server/auth_middleware.go).

## Rate limiting

`PerKeyRateLimiter(rps, burst, keyFunc)` runs one token bucket per key. Idle buckets are cleaned up, and the
returned stop function ends that cleanup. Each service picks its key:

- ssm: `PerActionRateLimiter` keys on the `X-Amz-Target` action.
- sqs: `PerQueueRateLimiter` keys on the queue name in the URL path.

`GlobalRateLimiter` shares a single bucket across all requests.

## Web UI

The shared layout renders the service name and navigation from `ui.Base`. Pages embed `ui.Page`:

```go
base := ui.Base{ServiceName: "OpenSQS", NavLinks: []ui.NavLink{{Key: "queues", Href: "/", Text: "Queues"}}}
templates := ui.ParsePages(map[string]string{"index": indexHTML}, nil) // pages are combined with the shared layout
creds := ui.NewCredentialHandler(store, log, endpointURL, region, accountID, renderCredentials)
ui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opensqs_", renderMetrics)
server := ui.NewServer(port, mux, tlsCfg) // adds security headers and CSRF protection
```

The `/credentials` and `/metrics` pages, the stylesheet and the scripts come from the shared package. Services keep
their own routes and templates (for example sqs queue pages and ssm parameter, document, instance and session pages).

## Adding a new server

1. Load the config with `pkgs/v1/common/config` and build listeners with `serverbase`, `health` and `metrics`.
2. Wire the API with `middleware.Chain(middleware.RequestLogger(log), rateLimiter, middleware.Auth(opts))`,
   where `opts` uses your service name and wire-format error writer.
3. Build the UI from `ui.Base`, `ui.ParsePages`, `ui.NewCredentialHandler` and `ui.MetricRoutes`.

`bazel run //tools/scaffold -- new <name>` generates a server wired exactly this way. See
[adding-a-service.md](adding-a-service.md).
