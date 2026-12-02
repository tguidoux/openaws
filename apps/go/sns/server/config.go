package main

import (
	"fmt"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// ServerConfig holds all configuration for the OpenSNS server.
type ServerConfig struct {
	// Server is the HTTP server configuration.
	Server ServerHTTPConfig `yaml:"server"`
	// Sns is the service-specific configuration section.
	Sns SnsConfig `yaml:"sns"`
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

// SnsConfig holds the service-specific settings.
type SnsConfig struct {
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
	// it as the SNS__SERVERSECRET environment variable. It encrypts platform
	// application credentials (FCM, APNs, VAPID keys) and the message signing
	// key at rest: changing it makes stored credentials unreadable.
	ServerSecret string `yaml:"serverSecret"`
	// PublicURL is the base URL subscribers use to reach the API
	// (SubscribeURL, UnsubscribeURL, SigningCertURL). Defaults to
	// http(s)://<nodeAddress>.
	PublicURL string `yaml:"publicUrl"`
	// CORSAllowedOrigins are the browser origins allowed to call the device
	// API (/opensns/v1/device/..., Flutter web). Empty allows any origin.
	CORSAllowedOrigins []string `yaml:"corsAllowedOrigins"`
	// Delivery tunes the delivery pipeline.
	Delivery DeliveryConfig `yaml:"delivery"`
	// Providers configures how messages leave OpenSNS.
	Providers ProvidersConfig `yaml:"providers"`
}

// DeliveryConfig tunes the delivery pipeline.
type DeliveryConfig struct {
	// Workers is the number of concurrent deliveries (default 16).
	Workers int `yaml:"workers"`
	// MaxAttempts is the number of attempts before a message is
	// dead-lettered or dropped (default 10).
	MaxAttempts int `yaml:"maxAttempts"`
	// RetryBaseDelaySeconds is the first retry delay, doubled per attempt
	// (default 1) up to RetryMaxDelaySeconds (default 300).
	RetryBaseDelaySeconds int `yaml:"retryBaseDelaySeconds"`
	RetryMaxDelaySeconds  int `yaml:"retryMaxDelaySeconds"`
	// LogSize is the number of delivery log records kept (default 1000).
	LogSize int `yaml:"logSize"`
}

// ProvidersConfig configures the delivery providers. Mobile push providers
// (FCM, APNs, Web Push, fake) take their credentials from each platform
// application; HTTP/S needs no credentials.
type ProvidersConfig struct {
	// HTTP configures http/https subscriptions.
	HTTP HTTPProviderConfig `yaml:"http"`
	// SQS configures sqs subscriptions and dead-letter queues.
	SQS SQSProviderConfig `yaml:"sqs"`
	// Email configures email/email-json subscriptions (disabled without host).
	Email SMTPProviderConfig `yaml:"email"`
	// SMS configures SMS ("log", "twilio" or "" to disable).
	SMS SMSProviderConfig `yaml:"sms"`
	// Fake enables the FAKE platform, which captures notifications in
	// memory (UI "Test inbox") instead of sending them.
	Fake FakeProviderConfig `yaml:"fake"`
}

// HTTPProviderConfig configures http/https deliveries.
type HTTPProviderConfig struct {
	// AllowPrivateNetworks allows subscriptions to loopback and private
	// addresses (local development; off in production to prevent SSRF).
	AllowPrivateNetworks bool `yaml:"allowPrivateNetworks"`
	// TimeoutSeconds bounds one delivery (default 15).
	TimeoutSeconds int `yaml:"timeoutSeconds"`
}

// SQSProviderConfig configures sqs deliveries (OpenSQS or AWS SQS).
type SQSProviderConfig struct {
	// Endpoint is the SQS API URL ("http://sqs:9324" for OpenSQS). Empty
	// uses AWS (https://sqs.<region>.amazonaws.com).
	Endpoint string `yaml:"endpoint"`
	// AccessKeyID / SecretAccessKey sign the requests (SNS__PROVIDERS__SQS__SECRETACCESSKEY).
	AccessKeyID     string `yaml:"accessKeyId"`
	SecretAccessKey string `yaml:"secretAccessKey"`
}

// SMTPProviderConfig configures email deliveries.
type SMTPProviderConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	// Password (SNS__PROVIDERS__EMAIL__PASSWORD).
	Password string `yaml:"password"`
	// From is the sender ("OpenSNS <no-reply@example.com>").
	From string `yaml:"from"`
	// TLS is "starttls" (default), "tls" or "none".
	TLS string `yaml:"tls"`
}

// SMSProviderConfig configures SMS deliveries.
type SMSProviderConfig struct {
	// Type is "log" (write SMS to the server log), "twilio" or "" (disabled).
	Type   string       `yaml:"type"`
	Twilio TwilioConfig `yaml:"twilio"`
}

// TwilioConfig configures the Twilio SMS provider.
type TwilioConfig struct {
	AccountSID string `yaml:"accountSid"`
	// AuthToken (SNS__PROVIDERS__SMS__TWILIO__AUTHTOKEN).
	AuthToken           string `yaml:"authToken"`
	From                string `yaml:"from"`
	MessagingServiceSID string `yaml:"messagingServiceSid"`
}

// FakeProviderConfig configures the FAKE platform.
type FakeProviderConfig struct {
	// Enabled defaults to true.
	Enabled *bool `yaml:"enabled"`
	// Capture also captures messages of every other protocol/platform
	// instead of sending them (end-to-end tests without real providers).
	Capture bool `yaml:"capture"`
}

// IsEnabled returns true unless explicitly disabled.
func (c FakeProviderConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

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
	if c.Sns.Region == "" {
		return fmt.Errorf("sns.region is required")
	}
	if c.Sns.AccountID == "" {
		return fmt.Errorf("sns.accountId is required")
	}
	if c.Sns.ServerSecret == "" {
		return fmt.Errorf("sns.serverSecret is required")
	}
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 0 and 65535")
	}
	switch c.Sns.StorageType {
	case "", "memory":
	case "sqlite":
		if c.Sns.SQLitePath == "" {
			return fmt.Errorf("sns.sqlitePath is required when storageType is sqlite")
		}
	case "badger":
		if c.Sns.BadgerPath == "" {
			return fmt.Errorf("sns.badgerPath is required when storageType is badger")
		}
	case "postgres":
		if c.Sns.PostgresDSN == "" {
			return fmt.Errorf("sns.postgresDsn is required when storageType is postgres")
		}
	default:
		return fmt.Errorf("sns.storageType must be one of: memory, sqlite, badger, postgres (got %q)", c.Sns.StorageType)
	}
	switch c.Sns.Providers.SMS.Type {
	case "", "log", "twilio":
	default:
		return fmt.Errorf("sns.providers.sms.type must be one of: log, twilio (got %q)", c.Sns.Providers.SMS.Type)
	}
	switch c.Sns.Providers.Email.TLS {
	case "", "starttls", "tls", "none":
	default:
		return fmt.Errorf("sns.providers.email.tls must be one of: starttls, tls, none (got %q)", c.Sns.Providers.Email.TLS)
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
