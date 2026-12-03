# OpenFlags Examples

Ready-to-use examples for running OpenFlags and using feature flags from your applications.

| Example | What it shows |
|---------|---------------|
| [commands/quick-start.sh](commands/quick-start.sh) | AWS CLI: create an application, environments and a feature flag profile, store and deploy flags, read them with AppConfigData |
| [docker-compose/](docker-compose/docker-compose.yml) | OpenFlags with SQLite persistence, seeded credentials and a seeded application |
| [kubernetes/k8s.yaml](kubernetes/k8s.yaml) | Plain Kubernetes manifests (prefer the Helm chart) |
| [Go SDK example](../../apps/go/flags/playground/sdk_example/main.go) | Local evaluation with `pkgs/v1/flags/client` |
| [terraform/main.tf](terraform/main.tf) | Terraform `hashicorp/aws`: application, environment, flag profile, version, deployment |

## Quick reference

| How | Command |
|-----|---------|
| Run locally | `bazel run //apps/go/flags/server:flags-server` (seeds a `demo` application) |
| Docker | `docker run -p 9370:9370 -p 9371:9371 -e FLAGS__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/flags-server:latest` |
| Compose | `docker compose -f examples/flags/docker-compose/docker-compose.yml up` |
| Helm | `helm install flags deploy/helm/flags --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set flags.enabled=true --set flags.secret.serverSecret=...` |

## AWS CLI

OpenFlags implements the AppConfig and AppConfigData APIs on one endpoint:

```bash
export AWS_ENDPOINT_URL=http://localhost:9370 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production

aws appconfig list-applications
TOKEN=$(aws appconfigdata start-configuration-session --application-identifier demo \
  --environment-identifier prod --configuration-profile-identifier flags \
  --query InitialConfigurationToken --output text)
aws appconfigdata get-latest-configuration --configuration-token "$TOKEN" flags.json && cat flags.json
```

## Browser / mobile (SDK keys)

Create an SDK key for an environment in the web UI, then fetch the GrowthBook-compatible payload
(CORS-enabled, ETag-cached) or evaluate remotely:

```bash
curl http://localhost:9370/openflags/v1/sdk/sdk-XXXX
curl -X POST http://localhost:9370/openflags/v1/sdk/sdk-XXXX/evaluate -d '{"attributes":{"id":"user-1","plan":"beta"}}'
```

```js
// GrowthBook JS SDK pointed at OpenFlags
import { GrowthBook } from "@growthbook/growthbook";
const gb = new GrowthBook({ apiHost: "http://localhost:9370", clientKey: "sdk-XXXX",
  attributes: { id: "user-1", plan: "beta" } });
```

> GrowthBook SDKs fetch `{apiHost}/api/features/{clientKey}`, which OpenFlags serves as an alias of
> `/openflags/v1/sdk/{key}` (see [docs/flags/sdk.md](../../docs/flags/sdk.md)).
