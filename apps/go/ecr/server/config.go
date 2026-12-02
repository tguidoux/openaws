package main

import (
	"fmt"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// ServerConfig holds all configuration for the OpenECR server.
type ServerConfig struct {
	// Server is the HTTP server configuration.
	Server ServerHTTPConfig `yaml:"server"`
	// Ecr is the service-specific configuration section.
	Ecr EcrConfig `yaml:"ecr"`
	// Log is the logging configuration.
	Log LogConfig `yaml:"log"`
	// Health is the health check server configuration.
	Health HealthConfig `yaml:"health"`
	// UI is the web dashboard configuration.
	UI UIConfig `yaml:"ui"`
	// Metrics is the Prometheus metrics server configuration.
	Metrics MetricsConfig `yaml:"metrics"`
	// Environment is the deployment environment.
	Environment environment.Environment `yaml:"environment"`
	// Auth controls SigV4 request authentication.
	Auth AuthConfig `yaml:"auth"`
	// RequestLogging controls structured HTTP request logging.
	RequestLogging RequestLoggingConfig `yaml:"requestLogging"`
	// RateLimit controls per-action and global API rate limiting.
	RateLimit RateLimitConfig `yaml:"rateLimit"`
	// OpenAWS configures the optional admin API and console registration
	// (pkgs/v1/server/console).
	OpenAWS console.Integration `yaml:"openaws"`
	// Startup seeds repositories at startup.
	Startup StartupConfig `yaml:"startup"`
}

// StartupConfig lists resources created at startup when missing.
type StartupConfig struct {
	// Repositories to create (matched by name; existing ones are kept).
	Repositories []StartupRepository `yaml:"repositories"`
}

// StartupRepository is a repository seeded at startup.
type StartupRepository struct {
	// Name of the repository.
	Name string `yaml:"name"`
	// ImageTagMutability: MUTABLE (default) or IMMUTABLE.
	ImageTagMutability string `yaml:"imageTagMutability"`
	// ScanOnPush enables scan-on-push.
	ScanOnPush bool `yaml:"scanOnPush"`
	// Tags are resource tags.
	Tags map[string]string `yaml:"tags"`
}

// ServerHTTPConfig holds HTTP server settings.
type ServerHTTPConfig struct {
	// Host is the address the API server listens on.
	Host string `yaml:"host"`
	// Port is the port the API server listens on.
	Port int `yaml:"port"`
	// TLS optionally serves the API over HTTPS.
	TLS tlsconfig.Config `yaml:"tls"`
}

// EcrConfig holds the service-specific settings.
type EcrConfig struct {
	// NodeAddress is the external address clients use to reach the server
	// (host:port). It builds repositoryUri and the registry proxy endpoint.
	NodeAddress string `yaml:"nodeAddress"`
	// Region is the AWS region used in ARNs and the SigV4 credential scope.
	Region string `yaml:"region"`
	// AccountID is the AWS account ID used in ARNs.
	AccountID string `yaml:"accountId"`
	// StorageType is the storage backend for domain data and credentials:
	// "memory", "sqlite", "badger" or "postgres".
	StorageType string `yaml:"storageType"`
	// SQLitePath is the database file used when StorageType is "sqlite".
	SQLitePath string `yaml:"sqlitePath"`
	// BadgerPath is the directory used when StorageType is "badger".
	BadgerPath string `yaml:"badgerPath"`
	// PostgresDSN is the connection string used when StorageType is "postgres".
	PostgresDSN string `yaml:"postgresDsn"`
	// ServerSecret is the per-instance secret. Every Helm deployment injects
	// it as the ECR__SERVERSECRET environment variable; it signs the ECR
	// authorization tokens (GetAuthorizationToken).
	ServerSecret string `yaml:"serverSecret"`
	// AuthTokenTTLHours is how long an ECR authorization token is valid
	// (default 12, like AWS).
	AuthTokenTTLHours int `yaml:"authTokenTtlHours"`
	// BlobStorage configures where image blobs (layers, configs) live.
	BlobStorage BlobStorageConfig `yaml:"blobStorage"`
	// GC configures the background blob garbage collector.
	GC GCConfig `yaml:"gc"`
	// LifecycleIntervalSeconds is how often lifecycle policies are applied
	// (0 disables the background evaluator).
	LifecycleIntervalSeconds int `yaml:"lifecycleIntervalSeconds"`
	// MaxUploadSizeBytes bounds a single blob upload (0 = unlimited).
	MaxUploadSizeBytes int64 `yaml:"maxUploadSizeBytes"`
	// PullThrough lists the upstream registry credentials, keyed by the
	// rule's ECR repository prefix.
	PullThrough PullThroughConfig `yaml:"pullThrough"`
	// RegistryBasicAuth lets registry clients log in with HTTP Basic
	// "<AccessKeyId>:<secret>" (a static `docker login`), besides the
	// 12-hour authorization token. Authenticated like SigV4 (OpenIAM when
	// enabled) and authorized per request.
	RegistryBasicAuth bool `yaml:"registryBasicAuth"`
	// CreateOnPush creates a missing repository on the first push to it,
	// authorized as ecr:CreateRepository.
	CreateOnPush bool `yaml:"createOnPush"`
}

// BlobStorageConfig selects and configures the blob backend.
type BlobStorageConfig struct {
	// Type is "filesystem" (default), "memory" or "s3". It defaults to
	// "memory" when storageType is memory and no type is set.
	Type string `yaml:"type"`
	// Path is the directory of the filesystem backend.
	Path string `yaml:"path"`
	// S3 configures the S3 backend.
	S3 S3BlobConfig `yaml:"s3"`
}

// S3BlobConfig configures the S3 blob backend.
type S3BlobConfig struct {
	Endpoint        string `yaml:"endpoint"`
	Bucket          string `yaml:"bucket"`
	Region          string `yaml:"region"`
	Prefix          string `yaml:"prefix"`
	AccessKeyID     string `yaml:"accessKeyId"`
	SecretAccessKey string `yaml:"secretAccessKey"`
	UsePathStyle    bool   `yaml:"usePathStyle"`
}

// GCConfig configures the background blob garbage collector.
type GCConfig struct {
	// Enabled turns the GC on (default true).
	Enabled *bool `yaml:"enabled"`
	// IntervalSeconds is how often a GC run happens (default 3600).
	IntervalSeconds int `yaml:"intervalSeconds"`
	// GracePeriodSeconds is how long unreferenced blobs are kept (default
	// 3600).
	GracePeriodSeconds int `yaml:"gracePeriodSeconds"`
}

// IsEnabled returns true unless explicitly set to false.
func (c GCConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// PullThroughConfig holds the pull-through cache settings.
type PullThroughConfig struct {
	// Upstreams maps an ECR repository prefix to the credentials used to
	// fetch from the upstream registry (anonymous when missing).
	Upstreams map[string]UpstreamConfig `yaml:"upstreams"`
}

// UpstreamConfig holds the credentials of one upstream registry.
type UpstreamConfig struct {
	// URL of the upstream registry (e.g. "https://registry-1.docker.io").
	URL string `yaml:"url"`
	// Username and Password authenticate against the upstream (Docker Hub
	// style basic auth).
	Username string `yaml:"username"`
	// Password is the upstream password or PAT.
	Password string `yaml:"password"`
	// Token is a bearer token (used instead of username/password).
	Token string `yaml:"token"`
}

// RequestLoggingConfig controls structured HTTP request logging.
type RequestLoggingConfig struct {
	// Enabled controls whether API requests are logged (default true).
	Enabled *bool `yaml:"enabled"`
}

// IsEnabled returns true unless explicitly set to false.
func (c RequestLoggingConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

// RateLimitConfig controls API rate limiting (pkgs/v1/server/middleware).
type RateLimitConfig struct {
	// Enabled controls whether rate limiting middleware is active.
	Enabled bool `yaml:"enabled"`
	// RequestsPerSecond is the maximum number of requests per second.
	RequestsPerSecond float64 `yaml:"requestsPerSecond"`
	// Burst is the maximum number of requests allowed in a burst.
	Burst int `yaml:"burst"`
	// PerAction controls whether the limit applies per action (true) or globally (false).
	PerAction bool `yaml:"perAction"`
}

// LogConfig holds logging settings.
type LogConfig struct {
	// Level is the minimum log level (debug, info, warn, error).
	Level string `yaml:"level"`
}

// HealthConfig holds health check server settings.
type HealthConfig struct {
	// Port is the port for the health check server (default: 8001).
	Port int `yaml:"port"`
}

// UIConfig holds web dashboard settings.
type UIConfig struct {
	// Enabled controls whether the UI server starts.
	Enabled bool `yaml:"enabled"`
	// Port is the port for the UI server.
	Port int `yaml:"port"`
	// AllowedHosts restricts the Host header of UI requests to these names
	// (e.g. ["sqs", "localhost"]; "*.example.com" matches subdomains). Empty
	// allows any host. Set it when the UI is reachable from browsers, to
	// defeat DNS rebinding. Env override: UI__ALLOWEDHOSTS=sqs,localhost.
	AllowedHosts []string `yaml:"allowedHosts"`
}

// MetricsConfig holds Prometheus metrics server settings.
type MetricsConfig struct {
	// Enabled controls whether the metrics server starts.
	Enabled bool `yaml:"enabled"`
	// Port is the port for the metrics server.
	Port int `yaml:"port"`
}

// AuthConfig controls SigV4 request authentication. When enabled, API
// requests must be signed with a credential from the credential store
// (created in the web UI or seeded with InitialCredentials).
type AuthConfig struct {
	// Enabled controls whether authentication is active.
	// Defaults to true when omitted.
	Enabled *bool `yaml:"enabled"`
	// InitialCredentials are imported into the credential store at startup
	// (skipped when the access key already exists).
	InitialCredentials []InitialCredential `yaml:"initialCredentials"`
}

// InitialCredential is a credential imported at startup.
type InitialCredential struct {
	// Label is a human-readable name (defaults to "imported").
	Label string `yaml:"label"`
	// AccessKeyID is the AWS-style access key ID.
	AccessKeyID string `yaml:"accessKeyId"`
	// SecretAccessKey is the AWS-style secret access key.
	SecretAccessKey string `yaml:"secretAccessKey"`
}

// IsEnabled returns true unless explicitly set to false.
func (c AuthConfig) IsEnabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// Validate implements config.ConfigI[ServerConfig].
func (c ServerConfig) Validate() error {
	if c.Ecr.Region == "" {
		return fmt.Errorf("ecr.region is required")
	}
	if c.Ecr.AccountID == "" {
		return fmt.Errorf("ecr.accountId is required")
	}
	if c.Ecr.ServerSecret == "" {
		return fmt.Errorf("ecr.serverSecret is required")
	}
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 0 and 65535")
	}
	switch c.Ecr.StorageType {
	case "", "memory":
	case "sqlite":
		if c.Ecr.SQLitePath == "" {
			return fmt.Errorf("ecr.sqlitePath is required when storageType is sqlite")
		}
	case "badger":
		if c.Ecr.BadgerPath == "" {
			return fmt.Errorf("ecr.badgerPath is required when storageType is badger")
		}
	case "postgres":
		if c.Ecr.PostgresDSN == "" {
			return fmt.Errorf("ecr.postgresDsn is required when storageType is postgres")
		}
	default:
		return fmt.Errorf("ecr.storageType must be one of: memory, sqlite, badger, postgres (got %q)", c.Ecr.StorageType)
	}
	switch c.Ecr.BlobStorage.Type {
	case "", "memory", "filesystem":
		if c.Ecr.BlobStorage.Type == "filesystem" && c.Ecr.BlobStorage.Path == "" {
			return fmt.Errorf("ecr.blobStorage.path is required when blobStorage.type is filesystem")
		}
	case "s3":
		if c.Ecr.BlobStorage.S3.Bucket == "" {
			return fmt.Errorf("ecr.blobStorage.s3.bucket is required when blobStorage.type is s3")
		}
	default:
		return fmt.Errorf("ecr.blobStorage.type must be one of: memory, filesystem, s3 (got %q)", c.Ecr.BlobStorage.Type)
	}
	if c.Ecr.AuthTokenTTLHours < 0 || c.Ecr.LifecycleIntervalSeconds < 0 || c.Ecr.MaxUploadSizeBytes < 0 {
		return fmt.Errorf("ecr.authTokenTtlHours, ecr.lifecycleIntervalSeconds and ecr.maxUploadSizeBytes must be >= 0")
	}
	if c.Ecr.GC.IntervalSeconds < 0 || c.Ecr.GC.GracePeriodSeconds < 0 {
		return fmt.Errorf("ecr.gc.intervalSeconds and ecr.gc.gracePeriodSeconds must be >= 0")
	}
	for _, r := range c.Startup.Repositories {
		if r.Name == "" {
			return fmt.Errorf("startup.repositories entries need a name")
		}
	}
	if c.RateLimit.Enabled && (c.RateLimit.RequestsPerSecond <= 0 || c.RateLimit.Burst <= 0) {
		return fmt.Errorf("rateLimit.requestsPerSecond and rateLimit.burst must be > 0 when rateLimit is enabled")
	}
	for _, ic := range c.Auth.InitialCredentials {
		if ic.AccessKeyID == "" || ic.SecretAccessKey == "" {
			return fmt.Errorf("auth.initialCredentials entries need accessKeyId and secretAccessKey")
		}
	}
	return nil
}

// WithValidation implements config.ConfigI[ServerConfig].
func (c ServerConfig) WithValidation() ServerConfig { return c }
