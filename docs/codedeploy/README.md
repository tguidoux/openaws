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

- API: `http://localhost:9390` (AWS JSON 1.1 with `X-Amz-Target: OpenCodeDeploy.<Action>` or
  `CodeDeploy_20141006.<Action>`, and Smithy RPCv2 CBOR: the AWS SDKs and CLI work with an endpoint override)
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
`PutLifecycleEventHookExecutionStatus`, or simulated by the ticker for groups without external hooks) fails the instance and the
deployment; `StopDeployment` stops an in-progress or `Ready` deployment.

### External hooks, approval and rollback (CI-driven deployments)

OpenCodeDeploy has no CodeDeploy agent, but a deployment group can hand its lifecycle events to an
external driver (a CI job, a script) and gate deployments behind an approval:

| Group setting | Effect |
|---------------|--------|
| Tag `openaws:lifecycle=external` | Events are not simulated: each one stays `InProgress` until `PutLifecycleEventHookExecutionStatus` reports it (`lifecycleEventHookExecutionId` = `<targetId>/<lifecycleEventName>`). |
| Tag `openaws:hook-timeout-seconds=<n>` | An external event running longer than `n` seconds (default 3600) fails the deployment. |
| `blueGreenDeploymentConfiguration.deploymentReadyOption = {actionOnTimeout: STOP_DEPLOYMENT, waitTimeInMinutes: n}` | New deployments wait in `Ready` until `ContinueDeployment` (UI: **Approve**, also on the home page's *Waiting for approval* list); `StopDeployment` (UI: **Reject**) stops them; they stop after `n` minutes (0: no limit). `CreateDeployment` with `autoApprove: true` skips the wait for callers allowed `codedeploy:ContinueDeployment` (else `AccessDenied`). The console's group forms set it (*Require approval* / *Auto-approve*). Deployments record `approvalMode` and `approvedBy` (see [Approval and auto-approve](api-reference.md#approval-and-auto-approve)). |
| `autoRollbackConfiguration = {enabled: true, events: [DEPLOYMENT_FAILURE]}` | A failed deployment starts a rollback deployment of the last successful revision (`rollbackInfo` links both; rollbacks skip the approval gate and never roll back themselves). |

A driver loop: `CreateDeployment` → poll `GetDeployment` until `InProgress` (approved) →
`ListDeploymentTargets` → `GetDeploymentTarget` → run the `InProgress` event's work → report it → repeat until the deployment
is `Succeeded` or `Failed` (then follow `rollbackInfo.rollbackDeploymentId`, whose events the driver
runs the same way).

## Terraform

Manage applications, deployment groups and deployment configurations with the official `hashicorp/aws` provider
(v5 or v6): point the `codedeploy` endpoint at OpenCodeDeploy.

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
    codedeploy = "http://localhost:9390"
  }
}

resource "aws_codedeploy_app" "shop" {
  name             = "shop"
  compute_platform = "Server"
}

resource "aws_codedeploy_deployment_group" "prod" {
  app_name              = aws_codedeploy_app.shop.name
  deployment_group_name = "prod"
  service_role_arn      = "arn:aws:iam::123456789012:role/codedeploy" # informational

  on_premises_instance_tag_filter {
    key   = "env"
    type  = "KEY_AND_VALUE"
    value = "prod"
  }
}
```

Supported: `aws_codedeploy_app`, `aws_codedeploy_deployment_group` (tag filters, auto rollback, deployment ready
option, tags such as `openaws:lifecycle = "external"`) and `aws_codedeploy_deployment_config` (`minimum_healthy_hosts`).
Deployments themselves are started by CI (`aws deploy create-deployment`), not Terraform.

Run it from [examples/codedeploy/terraform](../../examples/codedeploy/terraform/main.tf) against a local server (it uses the dev
key of `config.yaml`; pass your own with `-var access_key=... -var secret_key=...`):

```bash
cd examples/codedeploy/terraform
terraform init && terraform apply
```

The web UI's **Terraform** tab shows this setup with the endpoint of the running server and the full example.
See [docs/terraform.md](../terraform.md) for a provider block covering every service.

## Deploy

| How | Command |
|-----|---------|
| Helm | `helm install codedeploy deploy/helm/codedeploy --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set codedeploy.enabled=true --set codedeploy.secret.serverSecret=...` |

See [examples/codedeploy](../../examples/codedeploy/README.md) for more.
