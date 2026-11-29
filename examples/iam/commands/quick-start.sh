#!/usr/bin/env bash
#
# OpenIAM — quick start with the AWS CLI: users, policies, STS and enforcement on SQS.
#
# Usage:
#   docker compose -f examples/iam/docker-compose/docker-compose.yml up   # in another terminal
#   ./examples/iam/commands/quick-start.sh
#
# Or locally:
#   OPENAWS__TOKEN=t bazel run //apps/go/iam/server:iam-server
#   OPENAWS__TOKEN=t OPENAWS__IAM__URL=http://localhost:9380 bazel run //apps/go/sqs/server:sqs-server

set -euo pipefail

export AWS_REGION="${AWS_REGION:-us-east-1}" AWS_PAGER=""
export AWS_ENDPOINT_URL_IAM="${AWS_ENDPOINT_URL_IAM:-http://localhost:9380}"
export AWS_ENDPOINT_URL_STS="${AWS_ENDPOINT_URL_STS:-$AWS_ENDPOINT_URL_IAM}"
export AWS_ENDPOINT_URL_SQS="${AWS_ENDPOINT_URL_SQS:-http://localhost:9324}"
ACCOUNT=123456789012

# Root access key (auth.initialCredentials of the iam-server config).
as_root() { AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production "$@"; }

echo "── who am I (root)"
as_root aws sts get-caller-identity

echo "── create user dev + access key"
as_root aws iam create-user --user-name dev >/dev/null 2>&1 || true
key=$(as_root aws iam create-access-key --user-name dev --query 'AccessKey.[AccessKeyId,SecretAccessKey]' --output text)
as_dev() { AWS_ACCESS_KEY_ID=${key%%$'\t'*} AWS_SECRET_ACCESS_KEY=${key##*$'\t'} "$@"; }

echo "── dev has no permissions yet: AccessDenied"
as_dev aws sqs list-queues || true

echo "── allow dev to create and use queues named dev-*"
as_root aws iam put-user-policy --user-name dev --policy-name dev-queues --policy-document "{
  \"Version\": \"2012-10-17\",
  \"Statement\": [{\"Effect\": \"Allow\", \"Action\": \"sqs:*\", \"Resource\": \"arn:aws:sqs:*:${ACCOUNT}:dev-*\"}]}"
sleep 1
url=$(as_dev aws sqs create-queue --queue-name dev-jobs --query QueueUrl --output text)
as_dev aws sqs send-message --queue-url "$url" --message-body hello --query MessageId --output text

echo "── other queues stay denied"
as_dev aws sqs create-queue --queue-name prod-jobs || true

echo "── simulate"
as_root aws iam simulate-principal-policy --policy-source-arn "arn:aws:iam::${ACCOUNT}:user/dev" \
  --action-names sqs:SendMessage sqs:DeleteQueue --resource-arns "arn:aws:sqs:${AWS_REGION}:${ACCOUNT}:dev-jobs" \
  --query 'EvaluationResults[].[EvalActionName,EvalDecision]' --output text

echo "── role: dev assumes a read-only role"
as_root aws iam create-role --role-name dev-reader --assume-role-policy-document "{
  \"Version\": \"2012-10-17\",
  \"Statement\": [{\"Effect\": \"Allow\", \"Principal\": {\"AWS\": \"arn:aws:iam::${ACCOUNT}:user/dev\"}, \"Action\": \"sts:AssumeRole\"}]}" >/dev/null 2>&1 || true
as_root aws iam attach-role-policy --role-name dev-reader --policy-arn arn:aws:iam::aws:policy/AmazonSQSReadOnlyAccess
creds=$(as_dev aws sts assume-role --role-arn "arn:aws:iam::${ACCOUNT}:role/dev-reader" --role-session-name demo \
  --query 'Credentials.[AccessKeyId,SecretAccessKey,SessionToken]' --output text)
read -r sid ssecret stoken <<<"$creds"
AWS_ACCESS_KEY_ID=$sid AWS_SECRET_ACCESS_KEY=$ssecret AWS_SESSION_TOKEN=$stoken aws sts get-caller-identity --query Arn --output text
AWS_ACCESS_KEY_ID=$sid AWS_SECRET_ACCESS_KEY=$ssecret AWS_SESSION_TOKEN=$stoken aws sqs list-queues --query 'QueueUrls' --output text
