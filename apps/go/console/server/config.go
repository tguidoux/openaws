package main

import (
	"fmt"
	"time"

	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
)

// ServerConfig is the openaws console configuration.
type ServerConfig struct {
	// Server is the HTTP listener of the console.
	Server ServerHTTPConfig `yaml:"server"`
	// Log is the logging configuration.
	Log LogConfig `yaml:"log"`
	// Health is the health check server (non-local environments).
	Health HealthConfig `yaml:"health"`
	// Environment is the deployment environment.
	Environment environment.Environment `yaml:"environment"`
	// OpenAWS holds the token shared with every service: it authenticates
	// service registrations and the console's calls to the services' admin
	// API (env override OPENAWS__TOKEN). It uses the same type as the
	// services so a shared environment (OPENAWS__CONSOLE__URL, ...) is
	// accepted; the console only reads the token.
	OpenAWS console.Integration `yaml:"openaws"`
	// Console holds the console behaviour.
	Console ConsoleConfig `yaml:"console"`
}

// ServerHTTPConfig holds the HTTP listener settings.
type ServerHTTPConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

// LogConfig holds logging settings.
type LogConfig struct {
	Level string `yaml:"level"`
}

// HealthConfig holds health check settings.
type HealthConfig struct {
	Port int `yaml:"port"`
}

// ConsoleConfig holds the console behaviour.
type ConsoleConfig struct {
	// DisplayName is the default console title (onboarding can change it).
	DisplayName string `yaml:"displayName"`
	// Region and AccountID are the defaults for credentials the console creates.
	Region    string `yaml:"region"`
	AccountID string `yaml:"accountId"`
	// Login requires the password chosen during onboarding (default true).
	// Disable it only when network access to the console is restricted.
	Login *bool `yaml:"login"`
	// StatePath is the JSON file holding the onboarding state. Empty keeps it
	// in memory (onboarding is lost on restart).
	StatePath string `yaml:"statePath"`
	// ServiceTTLSeconds hides services that miss heartbeats for this long.
	ServiceTTLSeconds int `yaml:"serviceTtlSeconds"`
	// Services are static registrations (for services that cannot reach the
	// console). They never expire.
	Services []console.Registration `yaml:"services"`
}

// LoginEnabled reports whether the console requires a password.
func (c ConsoleConfig) LoginEnabled() bool { return c.Login == nil || *c.Login }

// ServiceTTL returns the heartbeat expiry (default: three heartbeats).
func (c ConsoleConfig) ServiceTTL() time.Duration {
	if c.ServiceTTLSeconds <= 0 {
		return 3 * console.DefaultInterval
	}
	return time.Duration(c.ServiceTTLSeconds) * time.Second
}

// Validate implements config.ConfigI[ServerConfig].
func (c ServerConfig) Validate() error {
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535")
	}
	for _, s := range c.Console.Services {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("console.services[%s]: %w", s.Name, err)
		}
	}
	return nil
}

// WithValidation implements config.ConfigI[ServerConfig].
func (c ServerConfig) WithValidation() ServerConfig { return c }
