package main

import (
	"fmt"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// ServerConfig holds all configuration for the OpenS3 server.
type ServerConfig struct {
	// Server is the HTTP server configuration.
	Server ServerHTTPConfig `yaml:"server"`
	// S3 is the service-specific configuration section.
	S3 S3Config `yaml:"s3"`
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

// S3Config holds the service-specific settings.
type S3Config struct {
	// NodeAddress is the external address clients use to reach the server
	// (host:port). The Helm chart defaults it to the in-cluster service address.
	NodeAddress string `yaml:"nodeAddress"`
	// Region is the AWS region used in ARNs and the SigV4 credential scope.
	Region string `yaml:"region"`
	// AccountID is the AWS account ID used in ARNs.
	AccountID string `yaml:"accountId"`
	// StorageType selects the storage backend for domain data and
	// credentials: "memory", "sqlite", "badger" or "postgres".
	StorageType string `yaml:"storageType"`
	// SQLitePath is the database file used when StorageType is "sqlite".
	SQLitePath string `yaml:"sqlitePath"`
	// BadgerPath is the data directory used when StorageType is "badger".
	BadgerPath string `yaml:"badgerPath"`
	// PostgresDSN is the connection string used when StorageType is "postgres".
	PostgresDSN string `yaml:"postgresDsn"`
	// ServerSecret is the per-instance secret. Every Helm deployment injects
	// it as the S3__SERVERSECRET environment variable; use it for
	// signing tokens or other derived secrets as the service grows.
	ServerSecret string `yaml:"serverSecret"`
	// DataStorage configures where object bodies live (metadata is in the
	// storageType backend).
	DataStorage DataStorageConfig `yaml:"dataStorage"`
	// BaseDomains enable virtual-hosted-style requests:
	// <bucket>.<baseDomain> addresses <bucket>. Path-style requests always
	// work.
	BaseDomains []string `yaml:"baseDomains"`
	// MaxObjectSizeBytes bounds a single PutObject / UploadPart body (0 =
	// 5 GiB, the AWS limit).
	MaxObjectSizeBytes int64 `yaml:"maxObjectSizeBytes"`
	// MultipartUploadTTLHours aborts multipart uploads older than this
	// (0 = 168 hours).
	MultipartUploadTTLHours int `yaml:"multipartUploadTtlHours"`
	// GCIntervalSeconds is how often unreferenced object bodies are swept
	// and stale uploads expired (0 = 3600, negative disables).
	GCIntervalSeconds int `yaml:"gcIntervalSeconds"`
	// InitialBuckets are created at startup when missing.
	InitialBuckets []InitialBucket `yaml:"initialBuckets"`
	// AnonymousAccess serves unsigned requests (no credentials at all) as
	// the anonymous principal, authorized only by bucket policy statements
	// that grant Principal "*", like AWS (default true). Without such a
	// policy unsigned requests are still denied with 403 AccessDenied. Env
	// override: S3__ANONYMOUSACCESS=false.
	AnonymousAccess *bool `yaml:"anonymousAccess"`
}

// AnonymousAccessEnabled returns true unless anonymousAccess is explicitly
// set to false.
func (c S3Config) AnonymousAccessEnabled() bool {
	return c.AnonymousAccess == nil || *c.AnonymousAccess
}

// DataStorageConfig selects the object body backend.
type DataStorageConfig struct {
	// Type is "memory" or "filesystem". It defaults to memory when
	// storageType is memory and to filesystem otherwise.
	Type string `yaml:"type"`
	// Path is the directory of the filesystem backend (default
	// /data/s3-objects).
	Path string `yaml:"path"`
}

// InitialBucket is a bucket created at startup.
type InitialBucket struct {
	// Name is the bucket name.
	Name string `yaml:"name"`
	// Versioning is "Enabled" or "Suspended" ("" leaves it unversioned).
	Versioning string `yaml:"versioning"`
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
	if c.S3.Region == "" {
		return fmt.Errorf("s3.region is required")
	}
	if c.S3.AccountID == "" {
		return fmt.Errorf("s3.accountId is required")
	}
	if c.S3.ServerSecret == "" {
		return fmt.Errorf("s3.serverSecret is required")
	}
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 0 and 65535")
	}
	switch c.S3.StorageType {
	case "", "memory":
	case "sqlite":
		if c.S3.SQLitePath == "" {
			return fmt.Errorf("s3.sqlitePath is required when storageType is sqlite")
		}
	case "badger":
		if c.S3.BadgerPath == "" {
			return fmt.Errorf("s3.badgerPath is required when storageType is badger")
		}
	case "postgres":
		if c.S3.PostgresDSN == "" {
			return fmt.Errorf("s3.postgresDsn is required when storageType is postgres")
		}
	default:
		return fmt.Errorf("s3.storageType must be one of: memory, sqlite, badger, postgres (got %q)", c.S3.StorageType)
	}
	switch c.S3.DataStorage.Type {
	case "", "memory", "filesystem":
	default:
		return fmt.Errorf("s3.dataStorage.type must be one of: memory, filesystem (got %q)", c.S3.DataStorage.Type)
	}
	for _, b := range c.S3.InitialBuckets {
		if b.Name == "" {
			return fmt.Errorf("s3.initialBuckets entries need a name")
		}
		if b.Versioning != "" && b.Versioning != "Enabled" && b.Versioning != "Suspended" {
			return fmt.Errorf("s3.initialBuckets[%s].versioning must be Enabled or Suspended", b.Name)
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
func (c ServerConfig) WithValidation() ServerConfig {
	return c
}
