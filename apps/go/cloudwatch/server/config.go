package main

import (
	"fmt"
	"time"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// ServerConfig holds all configuration for the OpenCloudWatch server.
type ServerConfig struct {
	// Server is the HTTP server configuration.
	Server ServerHTTPConfig `yaml:"server"`
	// Cloudwatch is the service-specific configuration section.
	Cloudwatch CloudwatchConfig `yaml:"cloudwatch"`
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
	// RateLimit controls global API rate limiting.
	RateLimit RateLimitConfig `yaml:"rateLimit"`
	// OpenAWS configures the optional admin API and console registration
	// (pkgs/v1/server/console).
	OpenAWS console.Integration `yaml:"openaws"`
	// Retention configures how long each storage tier keeps data.
	Retention RetentionConfig `yaml:"retention"`
	// Intake configures the Datadog, OTLP, Prometheus and StatsD intakes.
	Intake IntakeConfig `yaml:"intake"`
	// Prometheus configures the Prometheus query API (/api/v1/query...).
	Prometheus PrometheusConfig `yaml:"prometheus"`
	// Alarms configures the metric alarm evaluator.
	Alarms AlarmsConfig `yaml:"alarms"`
}

// AlarmsConfig configures the background evaluation of metric alarms.
type AlarmsConfig struct {
	// EvaluationEnabled controls whether alarms are evaluated (default true).
	// When false, alarms only change state through SetAlarmState.
	EvaluationEnabled *bool `yaml:"evaluationEnabled"`
	// EvaluationIntervalSeconds is how often every alarm is evaluated (default 60).
	EvaluationIntervalSeconds int `yaml:"evaluationIntervalSeconds"`
}

// IsEvaluationEnabled returns true unless explicitly set to false.
func (a AlarmsConfig) IsEvaluationEnabled() bool {
	return a.EvaluationEnabled == nil || *a.EvaluationEnabled
}

// EvaluationInterval returns the alarm evaluation interval.
func (a AlarmsConfig) EvaluationInterval() time.Duration {
	if a.EvaluationIntervalSeconds <= 0 {
		return time.Minute
	}
	return time.Duration(a.EvaluationIntervalSeconds) * time.Second
}

// RetentionConfig sets the retention of each storage tier (0 = default).
type RetentionConfig struct {
	// RawHours keeps 1-second buckets (default 24).
	RawHours int `yaml:"rawHours"`
	// MinuteDays keeps 1-minute rollups (default 15).
	MinuteDays int `yaml:"minuteDays"`
	// HourDays keeps 1-hour rollups (default 63).
	HourDays int `yaml:"hourDays"`
	// CompactionIntervalSeconds is how often expired data is deleted (default 600).
	CompactionIntervalSeconds int `yaml:"compactionIntervalSeconds"`
}

// CompactionInterval returns the compaction interval.
func (r RetentionConfig) CompactionInterval() time.Duration {
	if r.CompactionIntervalSeconds <= 0 {
		return 10 * time.Minute
	}
	return time.Duration(r.CompactionIntervalSeconds) * time.Second
}

// IntakeConfig configures the non-AWS intakes.
type IntakeConfig struct {
	// RequireAPIKey requires an openaws access key on every intake request
	// (Datadog DD-API-KEY, OTLP bearer/api-key, remote_write basic auth).
	// Defaults to auth.enabled.
	RequireAPIKey *bool `yaml:"requireApiKey"`
	// AcceptAccessKeyID also accepts a bare access key ID as the API key.
	// Access key IDs are not secret, so only enable this on trusted networks.
	AcceptAccessKeyID bool `yaml:"acceptAccessKeyId"`
	// MaxBodyBytes limits compressed request bodies (default 10 MiB).
	MaxBodyBytes int64 `yaml:"maxBodyBytes"`
	// MaxDecompressedBytes limits decompressed request bodies (default 64 MiB).
	MaxDecompressedBytes int64               `yaml:"maxDecompressedBytes"`
	Datadog              DatadogIntakeConfig `yaml:"datadog"`
	OTLP                 OTLPIntakeConfig    `yaml:"otlp"`
	RemoteWrite          RemoteWriteConfig   `yaml:"remoteWrite"`
	StatsD               StatsDIntakeConfig  `yaml:"statsd"`
}

// DatadogIntakeConfig configures the Datadog HTTP intake (/api/v1/series, /api/v2/series, ...).
type DatadogIntakeConfig struct {
	Enabled bool `yaml:"enabled"`
	// Namespace assigned to Datadog metrics (default "Datadog").
	Namespace string `yaml:"namespace"`
}

// OTLPIntakeConfig configures OTLP/HTTP (/v1/metrics on the API port) and OTLP/gRPC.
type OTLPIntakeConfig struct {
	Enabled bool `yaml:"enabled"`
	// Namespace prefix; "/<service.name>" is appended (default "OTLP").
	Namespace string `yaml:"namespace"`
	// ResourceAttributes lists the resource attributes kept as dimensions
	// (default: service.name, host.name, k8s.*, deployment.environment, ...).
	ResourceAttributes []string `yaml:"resourceAttributes"`
	// GRPC is the OTLP/gRPC listener.
	GRPC GRPCListenerConfig `yaml:"grpc"`
}

// GRPCListenerConfig configures the OTLP/gRPC listener.
type GRPCListenerConfig struct {
	Enabled bool `yaml:"enabled"`
	// Port defaults to 4317.
	Port int `yaml:"port"`
	// TLS optionally serves gRPC over TLS.
	TLS tlsconfig.Config `yaml:"tls"`
}

// RemoteWriteConfig configures Prometheus remote_write (/api/v1/write).
type RemoteWriteConfig struct {
	Enabled bool `yaml:"enabled"`
	// Namespace assigned to remote_write metrics (default "Prometheus").
	Namespace string `yaml:"namespace"`
}

// StatsDIntakeConfig configures the DogStatsD/StatsD UDP listener.
type StatsDIntakeConfig struct {
	Enabled bool `yaml:"enabled"`
	// Port defaults to 8125.
	Port int `yaml:"port"`
	// Namespace assigned to StatsD metrics (default "StatsD").
	Namespace string `yaml:"namespace"`
	// FlushIntervalSeconds is the aggregation interval (default 10).
	FlushIntervalSeconds int `yaml:"flushIntervalSeconds"`
	// AccountID receives StatsD metrics (UDP has no credentials; default cloudwatch.accountId).
	AccountID string `yaml:"accountId"`
}

// PrometheusConfig configures the Prometheus query API.
type PrometheusConfig struct {
	Enabled bool `yaml:"enabled"`
	// LookbackSeconds is the instant-vector lookback (default 300).
	LookbackSeconds int `yaml:"lookbackSeconds"`
	// QueryTimeoutSeconds bounds query evaluation (default 120).
	QueryTimeoutSeconds int `yaml:"queryTimeoutSeconds"`
}

// IntakeAuthRequired reports whether intake requests need an API key.
func (c ServerConfig) IntakeAuthRequired() bool {
	if c.Intake.RequireAPIKey != nil {
		return *c.Intake.RequireAPIKey
	}
	return c.Auth.IsEnabled()
}

func orDefault[T comparable](v, def T) T {
	var zero T
	if v == zero {
		return def
	}
	return v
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

// CloudwatchConfig holds the service-specific settings.
type CloudwatchConfig struct {
	// NodeAddress is the external address clients use to reach the server
	// (host:port). The Helm chart defaults it to the in-cluster service address.
	NodeAddress string `yaml:"nodeAddress"`
	// Region is the AWS region used in ARNs and the SigV4 credential scope.
	Region string `yaml:"region"`
	// AccountID is the AWS account ID used in ARNs.
	AccountID string `yaml:"accountId"`
	// StorageType selects the metric and credential store backend:
	// "memory", "sqlite", "badger" or "postgres".
	StorageType string `yaml:"storageType"`
	// SQLitePath is the database file used when StorageType is "sqlite".
	SQLitePath string `yaml:"sqlitePath"`
	// BadgerPath is the directory used when StorageType is "badger".
	BadgerPath string `yaml:"badgerPath"`
	// PostgresDSN is the connection string used when StorageType is "postgres".
	PostgresDSN string `yaml:"postgresDsn"`
	// ServerSecret is the per-instance secret. Every Helm deployment injects
	// it as the CLOUDWATCH__SERVERSECRET environment variable; use it for
	// signing tokens or other derived secrets as the service grows.
	ServerSecret string `yaml:"serverSecret"`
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

// RateLimitConfig controls global API rate limiting (pkgs/v1/server/middleware).
type RateLimitConfig struct {
	// Enabled controls whether rate limiting middleware is active.
	Enabled bool `yaml:"enabled"`
	// RequestsPerSecond is the maximum number of requests per second.
	RequestsPerSecond float64 `yaml:"requestsPerSecond"`
	// Burst is the maximum number of requests allowed in a burst.
	Burst int `yaml:"burst"`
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
	// AccountID is the account whose metrics the credential reads and
	// writes (default cloudwatch.accountId).
	AccountID string `yaml:"accountId"`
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
	if c.Cloudwatch.Region == "" {
		return fmt.Errorf("cloudwatch.region is required")
	}
	if c.Cloudwatch.AccountID == "" {
		return fmt.Errorf("cloudwatch.accountId is required")
	}
	if c.Cloudwatch.ServerSecret == "" {
		return fmt.Errorf("cloudwatch.serverSecret is required")
	}
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 0 and 65535")
	}
	switch c.Cloudwatch.StorageType {
	case "", "memory":
	case "sqlite":
		if c.Cloudwatch.SQLitePath == "" {
			return fmt.Errorf("cloudwatch.sqlitePath is required when storageType is sqlite")
		}
	case "badger":
		if c.Cloudwatch.BadgerPath == "" {
			return fmt.Errorf("cloudwatch.badgerPath is required when storageType is badger")
		}
	case "postgres":
		if c.Cloudwatch.PostgresDSN == "" {
			return fmt.Errorf("cloudwatch.postgresDsn is required when storageType is postgres")
		}
	default:
		return fmt.Errorf("cloudwatch.storageType must be one of: memory, sqlite, badger, postgres (got %q)", c.Cloudwatch.StorageType)
	}
	if c.Alarms.EvaluationIntervalSeconds < 0 {
		return fmt.Errorf("alarms.evaluationIntervalSeconds must not be negative")
	}
	if c.Retention.RawHours < 0 || c.Retention.MinuteDays < 0 || c.Retention.HourDays < 0 {
		return fmt.Errorf("retention values must not be negative")
	}
	for name, p := range map[string]int{"intake.otlp.grpc.port": c.Intake.OTLP.GRPC.Port, "intake.statsd.port": c.Intake.StatsD.Port} {
		if p < 0 || p > 65535 {
			return fmt.Errorf("%s must be between 0 and 65535", name)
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
