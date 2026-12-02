#!/usr/bin/env bash
#
# OpenSNS — quick start with the AWS CLI: a topic with an SQS subscriber, a
# FAKE mobile push application with a device, and publishes to the topic, the
# device and every device of a user. Open the web UI (Test inbox, Delivery
# log) to see the deliveries.
#
# Usage:
#   bazel run //apps/go/sns/server:sns-server     # in another terminal
#   ./examples/sns/commands/quick-start.sh

set -euo pipefail

# Credentials seeded by apps/go/sns/server/config.yaml (auth.initialCredentials).
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-AKIAIOSFODNN7EXAMPLE}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-dev-only-not-for-production}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-us-east-1}"
export AWS_ENDPOINT_URL="${AWS_ENDPOINT_URL:-http://localhost:9420}"
export AWS_PAGER=""
ACCOUNT="${ACCOUNT:-123456789012}"

echo "── Topic"
TOPIC=$(aws sns create-topic --name orders --query TopicArn --output text)
echo "$TOPIC"

echo "── SQS subscriber (delivered to OpenSQS/AWS SQS per sns.providers.sqs)"
aws sns subscribe --topic-arn "$TOPIC" --protocol sqs \
  --notification-endpoint "arn:aws:sqs:${AWS_DEFAULT_REGION}:${ACCOUNT}:orders-queue" \
  --attributes '{"FilterPolicy":"{\"kind\":[\"shipped\"]}"}' --query SubscriptionArn --output text

echo "── Mobile push: FAKE platform application + a device for user alice"
APP="arn:aws:sns:${AWS_DEFAULT_REGION}:${ACCOUNT}:app/FAKE/quick-start"
aws sns get-platform-application-attributes --platform-application-arn "$APP" >/dev/null 2>&1 ||
  aws sns create-platform-application --name quick-start --platform FAKE --attributes '{}' --output text
DEVICE=$(aws sns create-platform-endpoint --platform-application-arn "$APP" --token alice-phone \
  --attributes UserId=alice --query EndpointArn --output text)
echo "$DEVICE"
aws sns subscribe --topic-arn "$TOPIC" --protocol application --notification-endpoint "$DEVICE" \
  --query SubscriptionArn --output text

echo "── Publish to the topic (SQS + device)"
aws sns publish --topic-arn "$TOPIC" --subject "Order shipped" --message "Order #42 is on its way" \
  --message-attributes '{"kind":{"DataType":"String","StringValue":"shipped"}}' --query MessageId --output text

echo "── Publish to the device with a per-platform payload"
aws sns publish --target-arn "$DEVICE" --message-structure json \
  --message '{"default":"Hello","GCM":"{\"notification\":{\"title\":\"Hello\"},\"data\":{\"route\":\"/home\"}}","FAKE":"{\"title\":\"Hello\",\"data\":{\"route\":\"/home\"}}"}' \
  --query MessageId --output text

echo "── Publish to every device of alice (OpenSNS extension)"
aws sns publish --target-arn "arn:aws:sns:${AWS_DEFAULT_REGION}:${ACCOUNT}:user/alice" \
  --subject "Hi Alice" --message "Only for you" --query MessageId --output text

echo "Done: open http://localhost:9421 → Test inbox and Delivery log."
