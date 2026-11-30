#!/usr/bin/env bash
#
# OpenECR — quick start: create a repository with the AWS CLI, log docker in
# with the ECR authorization token, then push and pull an image.
#
# Usage:
#   bazel run //apps/go/ecr/server:ecr-server     # in another terminal
#   ./examples/ecr/commands/quick-start.sh
#
# Docker requires HTTPS for non-localhost registries; this script uses
# http://localhost:9390, which Docker accepts. For remote servers configure
# TLS (server.tls) or add the registry to Docker's insecure-registries.

set -euo pipefail

# Credentials seeded by apps/go/ecr/server/config.yaml (auth.initialCredentials).
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-AKIAIOSFODNN7EXAMPLE}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-dev-only-not-for-production}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-us-east-1}"
export AWS_ENDPOINT_URL="${AWS_ENDPOINT_URL:-http://localhost:9390}"

REGISTRY="${AWS_ENDPOINT_URL#http://}"
REGISTRY="${REGISTRY#https://}"
REPO="${REPO:-demo}"

echo "── Create a repository"
aws ecr create-repository --repository-name "$REPO" 2>/dev/null || \
  aws ecr describe-repositories --repository-names "$REPO" --query 'repositories[0].repositoryUri' --output text

echo "── Log docker in (ECR authorization token)"
aws ecr get-login-password | docker login --username AWS --password-stdin "$REGISTRY"

echo "── Push an image"
docker pull busybox:latest
docker tag busybox:latest "$REGISTRY/$REPO:latest"
docker push "$REGISTRY/$REPO:latest"

echo "── Pull it back"
docker pull "$REGISTRY/$REPO:latest"

echo "── List the images"
aws ecr describe-images --repository-name "$REPO"

echo "── Web UI: http://localhost:9391"
