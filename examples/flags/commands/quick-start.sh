#!/usr/bin/env bash
#
# OpenFlags — quick start with the AWS CLI (AppConfig + AppConfigData)
#
# Creates an application, two environments and a feature flag profile, stores
# a flag document with a targeting rule, deploys it, reads it back like an
# AppConfig client, and evaluates it with targeting through the OpenFlags API.
#
# Usage:
#   bazel run //apps/go/flags/server:flags-server     # in another terminal
#   ./examples/flags/commands/quick-start.sh
#
# See: examples/flags/README.md

set -euo pipefail

# Credentials seeded by apps/go/flags/server/config.yaml (auth.initialCredentials).
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-AKIAIOSFODNN7EXAMPLE}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-dev-only-not-for-production}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-us-east-1}"
export AWS_ENDPOINT_URL="${AWS_ENDPOINT_URL:-http://localhost:9370}"
export AWS_PAGER=""

WORKDIR="$(mktemp -d)"
trap 'rm -rf "${WORKDIR}"' EXIT

echo "── Create the application, environments and feature flag profile"
APP_ID=$(aws appconfig create-application --name quickstart --query Id --output text)
DEV_ID=$(aws appconfig create-environment --application-id "${APP_ID}" --name dev --query Id --output text)
PROD_ID=$(aws appconfig create-environment --application-id "${APP_ID}" --name prod --query Id --output text)
PROFILE_ID=$(aws appconfig create-configuration-profile --application-id "${APP_ID}" --name flags \
  --location-uri hosted --type AWS.AppConfig.FeatureFlags --query Id --output text)
echo "app=${APP_ID} dev=${DEV_ID} prod=${PROD_ID} profile=${PROFILE_ID}"

echo "── Store version 1: new_checkout is off, except for beta users and 20% of everyone"
cat > "${WORKDIR}/flags.json" <<'JSON'
{
  "version": "1",
  "flags": {
    "new_checkout": {
      "name": "New checkout",
      "attributes": {"color": {"constraints": {"type": "string", "enum": ["red", "blue"]}}},
      "_openflags": {
        "defaults": {"dev": {"enabled": true}},
        "rules": [
          {"id": "beta", "type": "force", "condition": {"plan": "beta"}, "value": {"enabled": true, "color": "blue"}},
          {"id": "ramp", "type": "rollout", "coverage": 0.2, "value": {"enabled": true}}
        ]
      }
    }
  },
  "values": {"new_checkout": {"enabled": false, "color": "red"}}
}
JSON
aws appconfig create-hosted-configuration-version --application-id "${APP_ID}" \
  --configuration-profile-id "${PROFILE_ID}" --content-type application/json \
  --content "fileb://${WORKDIR}/flags.json" --description "first version" "${WORKDIR}/out.json" >/dev/null

echo "── Deploy version 1 to both environments"
for ENV_ID in "${DEV_ID}" "${PROD_ID}"; do
  aws appconfig start-deployment --application-id "${APP_ID}" --environment-id "${ENV_ID}" \
    --configuration-profile-id "${PROFILE_ID}" --configuration-version 1 \
    --deployment-strategy-id OpenFlags.Instant --query '[DeploymentNumber,State]' --output text
done

echo "── Read the flags like an AppConfig client (default values per environment)"
for ENV in dev prod; do
  TOKEN=$(aws appconfigdata start-configuration-session --application-identifier quickstart \
    --environment-identifier "${ENV}" --configuration-profile-identifier flags \
    --query InitialConfigurationToken --output text)
  aws appconfigdata get-latest-configuration --configuration-token "${TOKEN}" "${WORKDIR}/${ENV}.json" >/dev/null
  echo "${ENV}: $(cat "${WORKDIR}/${ENV}.json")"
done

echo "── Create an SDK key and evaluate with targeting (no AWS credentials needed)"
cat <<EOF2
Open http://localhost:9371/apps/${APP_ID}/sdkkeys to create an SDK key for prod, then:
  curl -s -X POST ${AWS_ENDPOINT_URL}/openflags/v1/sdk/<sdk-key>/evaluate \\
    -d '{"attributes": {"id": "user-1", "plan": "beta"}}'
EOF2

echo "── Clean up with:"
echo "  aws appconfig delete-hosted-configuration-version --application-id ${APP_ID} --configuration-profile-id ${PROFILE_ID} --version-number 1"
echo "  (deployed versions are protected: delete the environments first)"
