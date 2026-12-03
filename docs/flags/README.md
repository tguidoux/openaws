# OpenFlags

OpenFlags is a self-hosted feature flag service that speaks the **AWS AppConfig** and **AppConfigData**
APIs, with **GrowthBook-style** targeting rules, percentage rollouts and A/B experiments on top.

- Manage flags in a web UI: one-click toggles per environment, targeting rules with a condition builder,
  gradual deployments with rollback, version history with diffs, an audit log and a test-evaluation panel.
- Use the AWS CLI, AWS SDKs or the AppConfig agent unchanged (`AWS_ENDPOINT_URL=http://localhost:9370`).
- Evaluate flags with targeting on the server (`/openflags/v1/evaluate`), or locally in your app with the
  Go SDK or any GrowthBook SDK (SDK keys, CORS, ETag caching).

| Document | Description |
|----------|-------------|
| [Concepts](concepts.md) | Applications, environments, profiles, versions, deployments, and how flags are served |
| [Flags and targeting](targeting.md) | Flag document format, rules, rollouts, experiments, conditions |
| [API reference](api-reference.md) | AppConfig, AppConfigData and OpenFlags extension endpoints |
| [SDKs](sdk.md) | Go SDK, GrowthBook SDKs, SDK keys, remote evaluation |
| [Configuration](configuration.md) | Server configuration file format and options |
| [Agent guide](AGENTS.md) | Layout and conventions for contributors |

## Quick start

```bash
bazel run //apps/go/flags/server:flags-server
```

| Endpoint | URL |
|----------|-----|
| API (AppConfig, AppConfigData, `/openflags/v1`) | `http://localhost:9370` |
| Web UI | `http://localhost:9371` |
| Metrics | `http://localhost:9372/metrics` |
| Health | `http://localhost:8001/health` (non-local environments) |

The local configuration seeds an access key and a `demo` application with `dev` and `prod`
environments and a `flags` profile, already deployed:

```bash
export AWS_ENDPOINT_URL=http://localhost:9370 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production

aws appconfig list-applications
TOKEN=$(aws appconfigdata start-configuration-session --application-identifier demo \
  --environment-identifier prod --configuration-profile-identifier flags \
  --query InitialConfigurationToken --output text)
aws appconfigdata get-latest-configuration --configuration-token "$TOKEN" flags.json && cat flags.json
# {"dark_mode":{"enabled":true},"new_checkout":{"enabled":false}}
```

Open `http://localhost:9371`, toggle `new_checkout` in `prod`, and poll again: the new value is served.

## What is supported

| Area | Support |
|------|---------|
| AppConfig control plane | Applications, environments, configuration profiles (`AWS.AppConfig.FeatureFlags`, `AWS.Freeform`; hosted only), hosted configuration versions, deployment strategies (predefined + custom), deployments (linear/exponential growth, bake time, stop/rollback, revert), `ValidateConfiguration` (feature flag schema + `JSON_SCHEMA` validators), tags, legacy `GetConfiguration` |
| AppConfigData | `StartConfigurationSession`, `GetLatestConfiguration` (stateless signed tokens, empty body when unchanged, gradual deployments split clients) |
| Targeting | GrowthBook / MongoDB-style conditions (`$eq`, `$in`, `$regex`, `$vgt`, `$elemMatch`, `$and`/`$or`/`$not`, ...), per-environment values and rules |
| Rollouts and experiments | Deterministic hashing (GrowthBook v2), percentage rollouts, weighted experiments with coverage, namespaces, prerequisites; tested against the GrowthBook SDK spec suite |
| Client SDKs | Go SDK (`pkgs/v1/flags/client`), GrowthBook SDKs (`/api/features/{sdkKey}`), remote evaluation |
| Operations | Audit log of every change, version diffs, Prometheus metrics, console integration, memory/SQLite/Badger/PostgreSQL storage |

Not supported: AppConfig extensions and extension associations, S3/SSM/Secrets Manager-sourced profiles,
KMS encryption of hosted versions, Lambda validators, CloudWatch alarm rollbacks, experiment statistics
(OpenFlags assigns variations and reports exposures through SDK callbacks; analyze them in your own
analytics pipeline).

## Terraform

Manage AppConfig resources with the official `hashicorp/aws` provider (v5 or v6): point the `appconfig` endpoint at
OpenFlags.

```hcl
provider "aws" {
  region                      = "us-east-1"
  access_key                  = "AKIA..."
  secret_key                  = "..."
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true

  endpoints {
    appconfig = "http://localhost:9370"
  }
}

resource "aws_appconfig_application" "shop" {
  name = "shop"
}

resource "aws_appconfig_configuration_profile" "flags" {
  application_id = aws_appconfig_application.shop.id
  name           = "flags"
  location_uri   = "hosted"
  type           = "AWS.AppConfig.FeatureFlags"
}
```

Supported: `aws_appconfig_application`, `aws_appconfig_environment`, `aws_appconfig_configuration_profile`,
`aws_appconfig_hosted_configuration_version`, `aws_appconfig_deployment_strategy`, `aws_appconfig_deployment` (tags
and import included). Targeting rules, rollouts and experiments live in the flag document (see
[targeting.md](targeting.md)) or the `/openflags/v1` API.

Run it from [examples/flags/terraform](../../examples/flags/terraform/main.tf) against a local server (it uses the dev
key of `config.yaml`; pass your own with `-var access_key=... -var secret_key=...`):

```bash
cd examples/flags/terraform
terraform init && terraform apply
```

The web UI's **Terraform** tab shows this setup with the endpoint of the running server and the full example.
See [docs/terraform.md](../terraform.md) for a provider block covering every service.

## openaws console

Like every openaws service, OpenFlags registers with the optional [openaws console](../console.md) when
`openaws.token` and `openaws.console.url` are set (`OPENAWS__TOKEN`, `OPENAWS__CONSOLE__URL`). The whole
flags UI is then available under `/services/flags/` in the console, and access keys created there work on
OpenFlags. The Helm umbrella chart, `apps/docker_compose/openaws` and `examples/openaws` wire this
automatically.

## Deploy

| How | Command |
|-----|---------|
| Docker | `docker run -p 9370:9370 -p 9371:9371 -e FLAGS__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/flags-server:latest` |
| Compose | `docker compose -f examples/flags/docker-compose/docker-compose.yml up` |
| Helm | `helm install flags deploy/helm/flags --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set flags.enabled=true --set flags.secret.serverSecret=...` |

See [examples/flags](../../examples/flags/README.md) for more.
