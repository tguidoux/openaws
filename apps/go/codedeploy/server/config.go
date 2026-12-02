package main

import (
	"fmt"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// ServerConfig holds all configuration for the OpenCodeDeploy server.
type ServerConfig struct {
	// Server is the HTTP server configuration.
	Server ServerHTTPConfig `yaml:"server"`
	// Codedeploy is the service-specific configuration section.
	Codedeploy CodedeployConfig `yaml:"codedeploy"`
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

// CodedeployConfig holds the service-specific settings.
type CodedeployConfig struct {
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
	// it as the CODEDEPLOY__SERVERSECRET environment variable; use it for
	// signing tokens or other derived secrets as the service grows.
	ServerSecret string `yaml:"serverSecret"`
	// DeploymentTickSeconds is how often in-progress deployments advance
	// (lifecycle events and batches) and hook/approval timeouts are checked.
	// Defaults to 5.
	DeploymentTickSeconds int `yaml:"deploymentTickSeconds"`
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
	if c.Codedeploy.Region == "" {
		return fmt.Errorf("codedeploy.region is required")
	}
	if c.Codedeploy.AccountID == "" {
		return fmt.Errorf("codedeploy.accountId is required")
	}
	if c.Codedeploy.ServerSecret == "" {
		return fmt.Errorf("codedeploy.serverSecret is required")
	}
	if c.Codedeploy.DeploymentTickSeconds < 0 {
		return fmt.Errorf("codedeploy.deploymentTickSeconds must not be negative")
	}
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 0 and 65535")
	}
	switch c.Codedeploy.StorageType {
	case "", "memory":
	case "sqlite":
		if c.Codedeploy.SQLitePath == "" {
			return fmt.Errorf("codedeploy.sqlitePath is required when storageType is sqlite")
		}
	case "badger":
		if c.Codedeploy.BadgerPath == "" {
			return fmt.Errorf("codedeploy.badgerPath is required when storageType is badger")
		}
	case "postgres":
		if c.Codedeploy.PostgresDSN == "" {
			return fmt.Errorf("codedeploy.postgresDsn is required when storageType is postgres")
		}
	default:
		return fmt.Errorf("codedeploy.storageType must be one of: memory, sqlite, badger, postgres (got %q)", c.Codedeploy.StorageType)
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
