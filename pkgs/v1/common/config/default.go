package config

import environment "github.com/tguidoux/openaws/pkgs/v1/common/environment"

// LocalAWSSSMEndpointURL is the default OpenSSM endpoint for local development.
const LocalAWSSSMEndpointURL = "http://localhost:9330"

// LocalAWSSQSEndpointURL is the default OpenSQS endpoint for local development.
const LocalAWSSQSEndpointURL = "http://localhost:9324"

func GetRegion(env environment.Environment) string {
	switch env {
	case environment.LOCAL:
		return ""
	default:
		return "us-east-1"
	}
}

func GetSSMRegion(env environment.Environment) string {
	return GetRegion(env)
}

func GetSQSRegion(env environment.Environment) string {
	return GetRegion(env)
}

func GetAWSSSMEndpointURL(env environment.Environment) string {
	switch env {
	case environment.LOCAL:
		return LocalAWSSSMEndpointURL
	default:
		return ""
	}
}

func GetAWSSQSEndpointURL(env environment.Environment) string {
	switch env {
	case environment.LOCAL:
		return LocalAWSSQSEndpointURL
	default:
		return ""
	}
}
