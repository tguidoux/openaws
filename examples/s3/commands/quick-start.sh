#!/usr/bin/env bash
#
# OpenS3 — quick start with the AWS CLI: buckets, objects, versioning,
# multipart uploads and presigned URLs.
#
# Usage:
#   bazel run //apps/go/s3/server:s3-server     # in another terminal
#   ./examples/s3/commands/quick-start.sh

set -euo pipefail

# Credentials seeded by apps/go/s3/server/config.yaml (auth.initialCredentials).
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-AKIAIOSFODNN7EXAMPLE}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-dev-only-not-for-production}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-us-east-1}"
export AWS_ENDPOINT_URL="${AWS_ENDPOINT_URL:-http://localhost:9410}"

BUCKET="quickstart-$(date +%s)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "── Create bucket s3://$BUCKET"
aws s3 mb "s3://$BUCKET"

echo "── Upload, list and download"
echo "hello from OpenS3" > "$TMP/hello.txt"
aws s3 cp "$TMP/hello.txt" "s3://$BUCKET/docs/hello.txt" --metadata owner=quickstart
aws s3 ls "s3://$BUCKET" --recursive
aws s3 cp "s3://$BUCKET/docs/hello.txt" -

echo "── Multipart upload (20 MiB, the CLI switches to multipart above 8 MiB)"
head -c $((20 * 1024 * 1024)) /dev/urandom > "$TMP/big.bin"
aws s3 cp "$TMP/big.bin" "s3://$BUCKET/big.bin"
aws s3api head-object --bucket "$BUCKET" --key big.bin --query '{ETag:ETag,Size:ContentLength}'

echo "── Versioning"
aws s3api put-bucket-versioning --bucket "$BUCKET" --versioning-configuration Status=Enabled
echo "v2" | aws s3 cp - "s3://$BUCKET/docs/hello.txt"
aws s3api list-object-versions --bucket "$BUCKET" --prefix docs/ --query 'Versions[].{Key:Key,VersionId:VersionId,IsLatest:IsLatest}'

echo "── Tagging"
aws s3api put-object-tagging --bucket "$BUCKET" --key docs/hello.txt --tagging 'TagSet=[{Key=env,Value=dev}]'
aws s3api get-object-tagging --bucket "$BUCKET" --key docs/hello.txt

echo "── Presigned URL (curl, no credentials)"
URL="$(aws s3 presign "s3://$BUCKET/docs/hello.txt" --expires-in 300)"
curl -sS "$URL"; echo

echo "── Clean up (versions and delete markers, then the bucket)"
aws s3api list-object-versions --bucket "$BUCKET" --output json \
  --query '{Objects: [Versions, DeleteMarkers][][].{Key:Key,VersionId:VersionId}}' > "$TMP/delete.json"
aws s3api delete-objects --bucket "$BUCKET" --delete "file://$TMP/delete.json" > /dev/null
aws s3 rb "s3://$BUCKET"
echo "done"
