package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"
)

func TestGetRegion(t *testing.T) {
	tests := []struct {
		name     string
		env      environment.Environment
		expected string
	}{
		{
			name:     "LOCAL environment returns empty string",
			env:      environment.LOCAL,
			expected: "",
		},
		{
			name:     "STAGING environment returns us-east-1",
			env:      environment.STAGING,
			expected: "us-east-1",
		},
		{
			name:     "PROD environment returns us-east-1",
			env:      environment.PROD,
			expected: "us-east-1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := config.GetRegion(tt.env)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGetSSMRegion(t *testing.T) {
	tests := []struct {
		name     string
		env      environment.Environment
		expected string
	}{
		{
			name:     "LOCAL environment returns empty string",
			env:      environment.LOCAL,
			expected: "",
		},
		{
			name:     "STAGING environment returns us-east-1",
			env:      environment.STAGING,
			expected: "us-east-1",
		},
		{
			name:     "PROD environment returns us-east-1",
			env:      environment.PROD,
			expected: "us-east-1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := config.GetSSMRegion(tt.env)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGetAWSSSMEndpointURL(t *testing.T) {
	tests := []struct {
		name     string
		env      environment.Environment
		expected string
	}{
		{
			name:     "LOCAL environment returns local endpoint",
			env:      environment.LOCAL,
			expected: config.LocalAWSSSMEndpointURL,
		},
		{
			name:     "STAGING environment returns empty string",
			env:      environment.STAGING,
			expected: "",
		},
		{
			name:     "PROD environment returns empty string",
			env:      environment.PROD,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := config.GetAWSSSMEndpointURL(tt.env)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestConstants(t *testing.T) {
	assert.Equal(t, "http://localhost:9330", config.LocalAWSSSMEndpointURL)
	assert.Equal(t, "http://localhost:9324", config.LocalAWSSQSEndpointURL)
}

func TestGetSQSRegion(t *testing.T) {
	tests := []struct {
		name     string
		env      environment.Environment
		expected string
	}{
		{
			name:     "LOCAL environment returns empty string",
			env:      environment.LOCAL,
			expected: "",
		},
		{
			name:     "STAGING environment returns us-east-1",
			env:      environment.STAGING,
			expected: "us-east-1",
		},
		{
			name:     "PROD environment returns us-east-1",
			env:      environment.PROD,
			expected: "us-east-1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := config.GetSQSRegion(tt.env)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGetAWSSQSEndpointURL(t *testing.T) {
	tests := []struct {
		name     string
		env      environment.Environment
		expected string
	}{
		{
			name:     "LOCAL environment returns local endpoint",
			env:      environment.LOCAL,
			expected: config.LocalAWSSQSEndpointURL,
		},
		{
			name:     "STAGING environment returns empty string",
			env:      environment.STAGING,
			expected: "",
		},
		{
			name:     "PROD environment returns empty string",
			env:      environment.PROD,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := config.GetAWSSQSEndpointURL(tt.env)
			assert.Equal(t, tt.expected, result)
		})
	}
}
