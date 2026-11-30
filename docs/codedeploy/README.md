# OpenCodeDeploy

OpenCodeDeploy is a self-hosted, AWS-API-compatible server for AWS CodeDeploy: applications,
deployment groups, deployment configurations, revisions and deployments with per-instance
lifecycle event logs, on the shared openaws storage backends.

| Document | Description |
|----------|-------------|
| [API reference](api-reference.md) | Operations, wire format and error codes |
| [Configuration](configuration.md) | Server configuration file format and options |
| [Adding a service](../adding-a-service.md) | How the scaffold works |

## Quick Start

```bash
bazel run //apps/go/codedeploy/server:codedeploy-server
```

- API: `http://localhost:9390` (AWS JSON 1.1, `X-Amz-Target: OpenCodeDeploy.<Action>`)
- Web UI: `http://localhost:9391` (applications, deployment groups, deployments with lifecycle events)
- Metrics: `http://localhost:9392/metrics`
- Health: `http://localhost:8001/health` (non-local environments)

With the AWS CLI:

```bash
export AWS_ENDPOINT_URL=http://localhost:9390
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE
export AWS_SECRET_ACCESS_KEY=dev-only-not-for-production
export AWS_DEFAULT_REGION=us-east-1

aws deploy create-application --application-name shop
aws deploy create-deployment-group --application-name shop --deployment-group-name prod \
    --service-role-arn arn:aws:iam::123456789012:role/deploy
aws deploy create-deployment --application-name shop --deployment-group-name prod \
    --revision '{"revisionType":"AppSpecContent","appSpecContent":{"content":"version: 0.0"}}'
aws deploy list-deployments --application-name shop
```

## How deployments work

A deployment group selects instances by EC2 tag filters (or every registered instance when it has
none; a group with no match deploys to a single simulated instance). `CreateDeployment` gives each
selected instance the in-place lifecycle event list — `ApplicationStop`, `DownloadBundle`,
`BeforeInstall`, `Install`, `AfterInstall`, `ApplicationStart`, `ValidateService` — and the server
ticker (`codedeploy.deploymentTickSeconds`, default 5s) advances events and instance batches,
respecting the deployment configuration's minimum healthy hosts (`CodeDeployDefault.AllAtOnce`,
`HalfAtATime`, `OneAtATime`, ...). A failed lifecycle event (reported through
`PutLifecycleEventHookExecutionStatus` or simulated by the ticker) fails the instance and the
deployment; `StopDeployment` stops an in-progress deployment.

## Deploy

| How | Command |
|-----|---------|
| Helm | `helm install codedeploy deploy/helm/codedeploy --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set codedeploy.enabled=true --set codedeploy.secret.serverSecret=...` |

See [examples/codedeploy](../../examples/codedeploy/README.md) for more.
