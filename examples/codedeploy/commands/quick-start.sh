#!/usr/bin/env bash
#
# OpenCodeDeploy — quick start: sends a SigV4-signed AWS JSON 1.1 request with curl.
#
# Usage:
#   bazel run //apps/go/codedeploy/server:codedeploy-server     # in another terminal
#   ./examples/codedeploy/commands/quick-start.sh

set -euo pipefail

# Credentials seeded by apps/go/codedeploy/server/config.yaml (auth.initialCredentials).
AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-AKIAIOSFODNN7EXAMPLE}"
AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-dev-only-not-for-production}"
AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-us-east-1}"
AWS_ENDPOINT_URL="${AWS_ENDPOINT_URL:-http://localhost:9390}"

call() { # <action> <json>
  curl -sS -X POST "${AWS_ENDPOINT_URL}/" \
    --aws-sigv4 "aws:amz:${AWS_DEFAULT_REGION}:codedeploy" \
    --user "${AWS_ACCESS_KEY_ID}:${AWS_SECRET_ACCESS_KEY}" \
    -H "Content-Type: application/x-amz-json-1.1" \
    -H "X-Amz-Target: OpenCodeDeploy.$1" \
    -d "$2"
  echo
}

echo "── Create an application"
call CreateApplication '{"applicationName":"shop"}'

echo "── Create a deployment group"
call CreateDeploymentGroup '{"applicationName":"shop","deploymentGroupName":"prod","deploymentConfigName":"CodeDeployDefault.OneAtATime"}'

echo "── Start a deployment of an inline AppSpec revision"
call CreateDeployment '{"applicationName":"shop","deploymentGroupName":"prod","revision":{"revisionType":"AppSpecContent","appSpecContent":{"content":"version: 0.0"}}}'

echo "── List deployments (the ticker advances them every 5 seconds)"
call ListDeployments '{"applicationName":"shop","deploymentGroupName":"prod"}'
