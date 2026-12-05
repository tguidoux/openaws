# Shared Packages

This document describes the packages shared by every openaws service — they live in
`pkgs/v1/common/` and must not import any service's domain code. Service-specific
packages (`pkgs/v1/ssm/...`, `pkgs/v1/sqs/...`) are documented in their service docs:

- SSM domain packages: [docs/ssm/shared-packages.md](ssm/shared-packages.md)
- SQS queue engine: [docs/sqs/queue-library.md](sqs/queue-library.md)

## Package Overview

```
pkgs/v1/common/
├── config/        # Configuration loading from YAML, env overrides, validation
├── credentials/   # SigV4 access-key store (memory, SQLite, Badger, Postgres)
├── environment/   # Environment enum (PROD, STAGING, LOCAL)
├── iampolicy/     # IAM policy language, condition operators and evaluator (OpenIAM + every service)
├── id/            # UUID / hex ID generation
├── kv/            # Transactional key-value store + memory/sqlite/badger/postgres backends
│   └── kvtest/    # Conformance suite every kv.Store backend must pass
└── logger/        # Structured JSON logging
```

---

## config

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/config`

**Files:** `config.go`, `default.go`

### Overview

Generic configuration loading from YAML files with environment-based path resolution and validation support.

### ConfigI Interface

```go
type ConfigI[ConfigType any] interface {
    Validate() error
    WithValidation() ConfigType
}
```

Any config struct that implements `Validate()` and `WithValidation()` can be loaded with the generic config loader.

### Config Struct

```go
type Config[ConfigType any] struct {
    ConfigPath string
    Config     ConfigType
    data       []byte  // unexported raw YAML data
}
```

### Functions

#### `NewConfig[ConfigType any](configPath string) Config[ConfigType]`

Reads and parses a YAML config file, then applies environment overrides
(see `ApplyEnvOverrides`). Panics on read or parse errors.

```go
cfg := config.NewConfig[MyConfig]("/path/to/config.yaml")
```

#### `NewConfigFromEnv[ConfigType ConfigI[ConfigType]](envVar ...string) *Config[ConfigType]`

Loads config from a path specified by environment variable. Falls back to
`DefaultConfigPath` (`config.yaml`).

```go
// Uses CONFIG_PATH env var, falls back to "config.yaml"
cfg := config.NewConfigFromEnv[MyConfig]()

// Use custom env var
cfg := config.NewConfigFromEnv[MyConfig]("MY_CONFIG_PATH")
```

#### `ApplyEnvOverrides(cfg any, environ []string) error`

Overlays `SECTION__KEY[__SUBKEY]=value` environment variables onto a config struct,
matching yaml tags case-insensitively. Only variables whose first segment matches a
top-level key are considered; scalar fields (string, bool, ints, floats, and pointers
to them) can be overridden. Example: `SSM__SERVERSECRET=...` overrides
`ssm.serverSecret`.

### Constants

| Constant | Value |
|----------|-------|
| `DefaultConfigPath` | `config.yaml` |
| `DefaultConfigEnvVar` | `CONFIG_PATH` |

### Default Endpoints (`default.go`)

AWS endpoint URLs for local environment:

| Constant | Value |
|----------|-------|
| `LocalAWSSSMEndpointURL` | `http://localhost:9330` |
| `LocalAWSSQSEndpointURL` | `http://localhost:9324` |

### Endpoint Functions

| Function | LOCAL | STAGING/PROD |
|----------|-------|--------------|
| `GetRegion(env)` | `""` | `us-east-1` |
| `GetSSMRegion(env)` | `""` | `us-east-1` |
| `GetSQSRegion(env)` | `""` | `us-east-1` |
| `GetAWSSSMEndpointURL(env)` | Local URL | `""` |
| `GetAWSSQSEndpointURL(env)` | Local URL | `""` |

---

## credentials

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/credentials`

**Files:** `credentials.go`, `memory.go`, `sqlite.go`, `badger.go`, `postgres.go`

### Overview

Storage for AWS-style credentials (Access Key ID, Secret Access Key, Region, Account ID)
created via the server web UI or seeded from configuration at startup. The same package
backs SigV4 authentication in every openaws server; implementations are selected by the
server's `storageType` config.

`Credential.SecretAccessKey` is only returned by `Create`, `Get`, `GetByAccessKeyID` and
`Import` — `List` omits it so secrets are never exposed in bulk.

### CredentialStore Interface

```go
type CredentialStore interface {
    // Create auto-generates a new access key id / secret for the given label,
    // region and account. The secret is only visible in the returned value.
    Create(label, region, accountID string) (*Credential, error)

    // Import stores a credential with an explicit access key id and secret,
    // used to seed the store at startup. Fails if the access key id already exists.
    Import(label, accessKeyID, secretAccessKey, region, accountID string) (*Credential, error)

    // List returns all credentials without secret access keys.
    List() ([]*Credential, error)

    // Get returns a single credential by ID, including the secret.
    Get(id string) (*Credential, error)

    // GetByAccessKeyID returns a credential by access key ID, including the
    // secret. Used for request authentication.
    GetByAccessKeyID(accessKeyID string) (*Credential, error)

    // Delete removes a credential by ID.
    Delete(id string) error

    // Close releases any resources held by the store.
    Close() error
}
```

| Backend | Constructor | Notes |
|---------|-------------|-------|
| Memory | `NewMemoryCredentialStore()` | No persistence; default when no storage type is configured |
| SQLite | `NewSQLiteCredentialStore(db *sql.DB)` | `credentials` table created on demand; shares the server's `*sql.DB` |
| Badger | `NewBadgerCredentialStore(db *badger.DB)` | `credentials:` key prefix isolates credentials from other data in the same DB |
| Postgres | `NewPostgresCredentialStore(db *sql.DB)` | `credentials` table created on demand; shares the server's `*sql.DB` |

### Key Generation

| Function | Output |
|----------|--------|
| `GenerateAccessKeyID()` | `"AKIA"` + 16 random uppercase alphanumeric characters (20 chars) |
| `GenerateSecretAccessKey()` | 40-char hex string (matches AWS secret key length) |
| `GenerateID()` | 16-char hex identifier for the credential row |
| `DeriveSigningKey(secret, date, region, service)` | SigV4 signing key (`kSigning`); OpenIAM hands it out instead of secrets |

---

## iampolicy

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/iampolicy`

The AWS IAM policy language, used by OpenIAM and by every service that enforces it:

- `Parse(text, IdentityPolicy|ResourcePolicy)` validates a document and returns `*Document`
  (`*MalformedError` explains the problem).
- `Evaluate(Request, Policies) Result` applies the AWS evaluation logic: explicit deny, root,
  identity policies limited by the permissions boundary and session policies, resource policies
  (same account vs cross account), and `RequireResourcePolicy` for trust policies.
  `Result.DenyMessage` builds the AWS `AccessDenied` message.
- `Context` holds the condition keys (case-insensitive). Every operator is implemented, including the
  `IfExists`, `ForAnyValue:` and `ForAllValues:` variants.
- `Identity` is the authenticated caller as OpenIAM returns it (ARN, account, policies, boundary,
  session policies, tags). `Compile()` parses and caches its documents, `GlobalContext()` returns the
  `aws:Principal*` keys, and `WithIdentity` / `IdentityFromContext` carry it on a request.

---

## environment

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/environment`

**File:** `env.go`

### Overview

Simple environment enum used throughout the codebase to switch behavior between deployment targets.

### Type

```go
type Environment string
```

### Constants

| Constant | Value | Description |
|----------|-------|-------------|
| `PROD` | `"prod"` | Production environment |
| `STAGING` | `"staging"` | Staging environment |
| `LOCAL` | `"local"` | Local development |

### Usage

```go
import "github.com/tguidoux/openaws/pkgs/v1/common/environment"

if env == environment.LOCAL {
    // Local-only behavior
}
```

---

## id

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/id`

**File:** `id.go`

### Overview

Cryptographically random identifier generation (`crypto/rand`), with a timestamp fallback
if the system entropy source is unavailable.

| Function | Output |
|----------|--------|
| `NewUUID()` | RFC 4122 version 4 UUID string |
| `NewHexID()` | 32-character hex string (16 bytes) |

---

## kv

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/kv`

**Files:** `kv.go` (+ `memory`, `sqlite`, `badger`, `postgres`, `kvtest` sub-packages)

### Overview

A minimal transactional key-value abstraction used by domain services. Keys are grouped
into buckets; values are bytes (domain packages store JSON via `kv.GetJSON`,
`kv.PutJSON`, `kv.ListJSON`).

```go
type Store interface {
    View(fn func(r Reader) error) error   // read-only transaction
    Update(fn func(tx Tx) error) error    // atomic read-write transaction (rolled back on error)
    Close() error
}
```

| Backend | Package | Notes |
|---------|---------|-------|
| Memory | `kv/memory` | Single RWMutex; buffered writes give rollback semantics |
| SQLite | `kv/sqlite` | One `kv(bucket, key, value)` table, byte-range prefix scans. `OpenDB` (used by `Open` and by OpenSQS) sets `busy_timeout`, WAL, `synchronous=NORMAL` and `_txlock=immediate` on every pooled connection |
| Badger | `kv/badger` | `kv:<bucket>\x00<key>` keys, retries on `ErrConflict` |
| Postgres | `kv/postgres` | Same schema as SQLite via `database/sql` + pgx |

`kv/kvtest.Run` is a conformance suite every backend must pass. **Never call `View`/`Update`
from inside another transaction** (the memory backend would deadlock) — domain packages
expose `...Tx` helpers (`kms.EncryptTx`, `tags.SetTx`, `instances.GetTx`, …) that join the
caller's transaction.

---

## logger

**Import:** `github.com/tguidoux/openaws/pkgs/v1/common/logger`

**Files:** `factory.go`, `contextual_logger.go`, `uncontextual_logger.go`

### Overview

Structured JSON logging built on Go's `log/slog` package. Provides two logger types:

- **Contextual** — Requires `context.Context` for each log call (for request-scoped tracing)
- **Uncontextual** — Uses `context.Background()` internally (simpler API)

Both implement `LoggerInterface`.

### LoggerInterface

```go
type LoggerInterface interface {
    Debug(msg string, extra ...map[string]any) LoggerInterface
    Info(msg string, extra ...map[string]any) LoggerInterface
    Error(msg string, extra ...map[string]any) LoggerInterface
    Warning(msg string, extra ...map[string]any) LoggerInterface
    Fatal(msg string, extra ...map[string]any) LoggerInterface
    Debugf(format string, args ...any) LoggerInterface
    Infof(format string, args ...any) LoggerInterface
    Errorf(format string, args ...any) LoggerInterface
    Warningf(format string, args ...any) LoggerInterface
    Fatalf(format string, args ...any) LoggerInterface
    WithExtra(extra ...map[string]any) LoggerInterface
    GetWriter() *os.File
    Printf(msg string, args ...interface{})
}
```

### LoggerType

```go
type LoggerType int

const (
    UncontextualLoggerType LoggerType = 0
    ContextLoggerType      LoggerType = 1
)
```

### Factory Functions

#### `New(name string, loggerType LoggerType, level ...slog.Level) LoggerInterface`

Creates a logger by type. Both types currently return `UncontextualLogger`.

```go
log := logger.New("my-service", logger.UncontextualLoggerType, slog.LevelInfo)
```

#### `NewUncontextual(name string, level ...slog.Level) LoggerInterface`

Creates an uncontextual logger.

```go
log := logger.NewUncontextual("my-service")
```

#### `NewContextual(name string, level ...slog.Level) *Logger`

Creates a contextual logger (returns concrete `*Logger` type).

```go
log := logger.NewContextual("my-service", slog.LevelDebug)
```

### Log Level Resolution

Log level is determined by:
1. Variadic `level` argument (if provided)
2. `DEBUG` environment variable (if set)
3. Default: `slog.LevelInfo`

### Output Format

JSON on `stdout`. Example:

```json
{
  "asctime": "2025-01-15T10:30:00.000Z",
  "level": "INFO",
  "msg": "Server started",
  "logger.name": "my-server",
  "extra": {"port": "9330"}
}
```

Note: The `time` field is renamed to `asctime` in the output.

### Contextual Logger (`*Logger`)

All methods take `context.Context` as first argument:

```go
log := logger.NewContextual("my-service")
log.Info(ctx, "Request received", map[string]any{"method": "POST", "path": "/"})
log.Infof(ctx, "Parameter %s created", name)
log.Error(ctx, "Failed to process", map[string]any{"error": err.Error()})
log.Fatal(ctx, "Critical failure")  // Calls os.Exit(1)
```

#### `WithExtra(extra ...map[string]any) *Logger`

Adds extra fields to the logger. Returns the same instance (fields accumulate):

```go
log := log.WithExtra(map[string]any{"requestId": "abc-123"})
log.Info(ctx, "Processing")  // Includes requestId in output
```

#### `Printf(msg string, args ...interface{})`

Implements the `rs/cors` Logger interface for compatibility with HTTP middleware.

### Uncontextual Logger (`*UncontextualLogger`)

Same API as contextual logger but without `context.Context`:

```go
log := logger.NewUncontextual("my-service")
log.Info("Server started", map[string]any{"port": "9330"})
log.Infof("Queue %s created", queueName)
log.Error("Failed", map[string]any{"error": err.Error()})
```

#### `GetLogger() *Logger`

Returns the underlying contextual `*Logger` for cases where context is needed:

```go
unctxLog := logger.NewUncontextual("my-service")
ctxLog := unctxLog.GetLogger()
ctxLog.Info(ctx, "With context")
```

### Method Chaining

All log methods return `LoggerInterface`, enabling chaining:

```go
log.Info("Step 1").
    WithExtra(map[string]any{"step": 1}).
    Info("Step 2")
```
