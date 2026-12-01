package main

import (
	"fmt"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// ServerConfig holds all configuration for the OpenTickets server.
type ServerConfig struct {
	// Server is the HTTP server configuration.
	Server ServerHTTPConfig `yaml:"server"`
	// Tickets is the service-specific configuration section.
	Tickets TicketsConfig `yaml:"tickets"`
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
	// Events configures webhook event delivery.
	Events EventsConfig `yaml:"events"`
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

// TicketsConfig holds the service-specific settings.
type TicketsConfig struct {
	// NodeAddress is the external address clients use to reach the server
	// (host:port). The Helm chart defaults it to the in-cluster service address.
	NodeAddress string `yaml:"nodeAddress"`
	// Region is the AWS region used in ARNs and the SigV4 credential scope.
	Region string `yaml:"region"`
	// AccountID is the AWS account ID used in ARNs.
	AccountID string `yaml:"accountId"`
	// StorageType selects the storage backend for tickets data and
	// credentials: "memory", "sqlite", "badger" or "postgres".
	StorageType string `yaml:"storageType"`
	// SQLitePath is the database file used when StorageType is "sqlite".
	SQLitePath string `yaml:"sqlitePath"`
	// BadgerPath is the database directory used when StorageType is "badger".
	BadgerPath string `yaml:"badgerPath"`
	// PostgresDSN is the connection string used when StorageType is "postgres".
	PostgresDSN string `yaml:"postgresDsn"`
	// Startup seeds a workspace (with members and teams) at boot; skipped
	// when a workspace with the same URL key exists.
	Startup []StartupWorkspace `yaml:"startup"`
	// ServerSecret is the per-instance secret. Every Helm deployment injects
	// it as the TICKETS__SERVERSECRET environment variable; use it for
	// signing tokens or other derived secrets as the service grows.
	ServerSecret string `yaml:"serverSecret"`
}

// StartupWorkspace is a workspace created at boot.
type StartupWorkspace struct {
	// Name is the workspace name.
	Name string `yaml:"name"`
	// UrlKey is the workspace URL key (derived from Name when empty).
	UrlKey string `yaml:"urlKey"`
	// Members are created in the workspace.
	Members []StartupMember `yaml:"members"`
	// Teams are created in the workspace with every member.
	Teams []StartupTeam `yaml:"teams"`
}

// StartupMember is a workspace member created at boot.
type StartupMember struct {
	Email       string `yaml:"email"`
	DisplayName string `yaml:"displayName"`
	// Role is ADMIN, MEMBER or GUEST (default MEMBER).
	Role string `yaml:"role"`
	// Principal is the access key ID whose API calls act as this member.
	Principal string `yaml:"principal"`
}

// StartupTeam is a team created at boot.
type StartupTeam struct {
	Key  string `yaml:"key"`
	Name string `yaml:"name"`
}

// EventsConfig configures webhook event delivery (pkgs/v1/tickets/dispatcher).
type EventsConfig struct {
	// Enabled controls whether queued webhook events are delivered
	// (default true). Events are always recorded in the outbox.
	Enabled *bool `yaml:"enabled"`
	// MaxAttempts is the number of attempts per delivery (default 8).
	MaxAttempts int `yaml:"maxAttempts"`
	// TimeoutSeconds bounds each delivery attempt (default 10).
	TimeoutSeconds int `yaml:"timeoutSeconds"`
	// AllowPrivateTargets permits webhook URLs on loopback/private networks.
	// Keep it false in production (SSRF protection).
	AllowPrivateTargets bool `yaml:"allowPrivateTargets"`
}

// IsEnabled returns true unless explicitly set to false.
func (c EventsConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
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
	if c.Tickets.Region == "" {
		return fmt.Errorf("tickets.region is required")
	}
	if c.Tickets.AccountID == "" {
		return fmt.Errorf("tickets.accountId is required")
	}
	if c.Tickets.ServerSecret == "" {
		return fmt.Errorf("tickets.serverSecret is required")
	}
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 0 and 65535")
	}
	switch c.Tickets.StorageType {
	case "", "memory":
	case "sqlite":
		if c.Tickets.SQLitePath == "" {
			return fmt.Errorf("tickets.sqlitePath is required when storageType is sqlite")
		}
	case "badger":
		if c.Tickets.BadgerPath == "" {
			return fmt.Errorf("tickets.badgerPath is required when storageType is badger")
		}
	case "postgres":
		if c.Tickets.PostgresDSN == "" {
			return fmt.Errorf("tickets.postgresDsn is required when storageType is postgres")
		}
	default:
		return fmt.Errorf("tickets.storageType must be one of: memory, sqlite, badger, postgres (got %q)", c.Tickets.StorageType)
	}
	for _, ws := range c.Tickets.Startup {
		if ws.Name == "" {
			return fmt.Errorf("tickets.startup entries need a name")
		}
	}
	if c.Events.MaxAttempts < 0 || c.Events.TimeoutSeconds < 0 {
		return fmt.Errorf("events.maxAttempts and events.timeoutSeconds must not be negative")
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
