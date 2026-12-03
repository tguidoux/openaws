# API reference

OpenCodeDeploy serves the AWS CodeDeploy API on one port (default `9390`) in two protocols:

- **AWS JSON 1.1**: the action is selected by the `X-Amz-Target: OpenCodeDeploy.<Action>` (or the AWS
  `CodeDeploy_20141006.<Action>`) header and the parameters are a JSON body.
- **Smithy RPCv2 CBOR** (current AWS SDKs): `POST /service/CodeDeploy_20141006/operation/<Action>`
  with a CBOR body; responses and errors are CBOR (`Smithy-Protocol: rpc-v2-cbor`).

Every request must be signed with SigV4 using the signing name **`codedeploy`** (what the AWS SDKs
do). Responses follow the AWS shapes (`application`, `deploymentInfo`, `deploymentGroupInfo`,
`deploymentConfigInfo`, name lists for `List*` operations, tags as `[{Key, Value}]`).

## Operations

| Operation | Notes |
|-----------|-------|
| CreateApplication / GetApplication / UpdateApplication / DeleteApplication / ListApplications | Applications group deployment groups and deployments |
| CreateDeploymentGroup / GetDeploymentGroup / UpdateDeploymentGroup / DeleteDeploymentGroup / ListDeploymentGroups | Deployment groups select instances by tag filters and carry a deployment configuration |
| CreateDeploymentConfig / GetDeploymentConfig / DeleteDeploymentConfig / ListDeploymentConfigs | Custom configurations; the `CodeDeployDefault.*` built-ins are preinstalled |
| CreateDeployment / GetDeployment / StopDeployment / ListDeployments / BatchGetDeployments | Deployments run the full lifecycle event list per instance |
| ContinueDeployment | Approves a deployment waiting in `Ready` (`deploymentWaitType: READY_WAIT`) |
| GetDeploymentTarget / ListDeploymentTargets / ListDeploymentInstances | Per-instance state and lifecycle events |
| PutLifecycleEventHookExecutionStatus | Records a lifecycle event result (Succeeded / Failed): `lifecycleEventHookExecutionId` is `<targetId>/<lifecycleEventName>` (the older `targetId` + `lifecycleEventName` members are accepted) |
| RegisterApplicationRevision / GetApplicationRevision / ListApplicationRevisions | Revisions are S3, GitHub, String or AppSpecContent locations |
| TagResource / UntagResource / ListTagsForResource | Tags on application, deployment group and deployment config ARNs |

Notes:

- IDs are prefixed hex strings (`app-…`, `dg-…`, `dc-…`, `d-…`), ARNs use
  `arn:aws:codedeploy:{region}:{account}:application:{name}` and
  `…:application:{app}:deploymentgroup:{group}`.
- `CreateDeployment` starts the deployment immediately, unless the group's deploymentReadyOption is
  `STOP_DEPLOYMENT` (see Approval). Each selected instance gets the in-place
  lifecycle event list (`ApplicationStop`, `DownloadBundle`, `BeforeInstall`, `Install`,
  `AfterInstall`, `ApplicationStart`, `ValidateService`); the server ticker advances events and
  batches, respecting the deployment configuration's minimum healthy hosts (simulated groups;
  external groups wait for reports). A deployment group
  with no matching instances deploys to a single simulated instance.
- `PutLifecycleEventHookExecutionStatus` with `status: Failed` fails the instance and the
  deployment, like a real deployment script failure.
- `StopDeployment` stops an in-progress or `Ready` deployment and marks its pending instances failed;
  it returns `{status: Succeeded, statusMessage}`. `ListDeploymentGroups` echoes `applicationName`.
- **External hooks**: a deployment group tagged `openaws:lifecycle=external` does not simulate
  lifecycle events; only the event in progress can be reported, the deployment finishes as soon as
  its last event is reported, and an event running longer than `openaws:hook-timeout-seconds`
  (default 3600) fails the deployment.
- **Approval**: a group with `blueGreenDeploymentConfiguration.deploymentReadyOption.actionOnTimeout`
  `STOP_DEPLOYMENT` creates deployments in `Ready`; `ContinueDeployment` starts them, and they are
  stopped after `waitTimeInMinutes` (0: no limit). `CONTINUE_DEPLOYMENT` starts them immediately.
  See [Approval and auto-approve](#approval-and-auto-approve).
- **Rollback**: `autoRollbackConfiguration` (deployment, else group) with `DEPLOYMENT_FAILURE` or
  `DEPLOYMENT_STOP_ON_REQUEST` starts a deployment of the group's last successful revision
  (`creator: codeDeployRollback`, no approval) and links both with `rollbackInfo`
  (`rollbackDeploymentId` / `rollbackTriggeringDeploymentId`). Rollbacks never roll back.
- Deleting an application deletes its deployment groups and deployments; deleting a deployment
  group deletes its deployments.
- The built-in `CodeDeployDefault.*` configurations cannot be deleted.
- Not implemented: GitHub/EC2/ECS/Lambda integrations, on-premises onboarding calls
  (`RegisterOnPremisesInstance`, ...), `CreateCloudFormationDeployment`, `GetOnPremisesInstance`,
  blue/green deployments and `ContinueDeployment` with `TERMINATION_WAIT`.

## Approval and auto-approve

**Per deployment (`autoApprove`, openaws extension).** `CreateDeployment` accepts an optional
`autoApprove: true` member. In a gated group (`STOP_DEPLOYMENT`) the deployment then starts immediately
instead of waiting in `Ready`. AWS SDK clients, whose CodeDeploy model has no such member, send the
`X-Openaws-Auto-Approve: true` header instead (it is included in the SigV4 signature like any header):

```json
{"applicationName": "shop", "deploymentGroupName": "prod", "autoApprove": true,
 "revision": {"revisionType": "String", "string": {"content": "sha=abc"}}}
```

With the AWS SDK for Go v2 (the AWS CLI validates members against the model, so it cannot send either):

```go
cd.CreateDeployment(ctx, in, awscd.WithAPIOptions(smithyhttp.AddHeaderValue("X-Openaws-Auto-Approve", "true")))
```

Auto-approving is approving: with OpenIAM enforced (`openaws.iam.url`), a request asking for it is
authorized for **both** `codedeploy:CreateDeployment` and `codedeploy:ContinueDeployment` on the deployment
group's ARN. A caller without `ContinueDeployment` gets `AccessDenied` (no silent fallback to `Ready`),
so a role that can only create deployments still needs a human approver. Without OpenIAM every
authenticated caller is allowed, as for `ContinueDeployment`. In a group without an approval gate the
member changes nothing.

> **IAM**: a deployer policy should **not** grant `codedeploy:ContinueDeployment` (nor `codedeploy:*`)
> unless that principal may deploy without a human. To let a trusted pipeline auto-approve only some
> apps, grant `ContinueDeployment` on those groups' ARNs (or with an `aws:ResourceTag` condition).

**Per group.** `deploymentReadyOption.actionOnTimeout` `CONTINUE_DEPLOYMENT` auto-approves every deployment
of the group; the console's group create and edit forms offer *Require approval* (`STOP_DEPLOYMENT`, with
the wait in minutes) and *Auto-approve* (`CONTINUE_DEPLOYMENT`). Changing it needs
`codedeploy:UpdateDeploymentGroup`.

**Audit trail (openaws extension fields of `deploymentInfo`).** `GetDeployment` / `BatchGetDeployments`
return:

| Field | Meaning |
|-------|---------|
| `createdBy` | Principal that created the deployment (IAM ARN with OpenIAM, else the access key) |
| `approvalMode` | `manual` (`ContinueDeployment` or the console's **Approve**), `auto-deployment` (`autoApprove`), `auto-group` (group set to `CONTINUE_DEPLOYMENT`); absent while waiting, for rollbacks and in groups without an approval setting |
| `approvedBy` | Principal that approved (`manual`) or auto-approved (`auto-deployment`) the deployment |
| `readyUntil` | While `Ready`: when the deployment stops if not approved (absent: no limit) |

Rollback deployments (`creator: codeDeployRollback`) still skip the approval gate and carry no approval fields.

**Console.** The home page shows how many deployments wait for approval and lists them (application,
group, revision, creator, time left before they stop) with **Approve** / **Reject** buttons; the
application and group pages show the same buttons on `Ready` rows, and the deployment page shows the time
left and the audit trail. With OpenIAM, **Approve** requires `codedeploy:ContinueDeployment`, **Reject**
`codedeploy:StopDeployment`, and *Auto-approve this deployment* `codedeploy:ContinueDeployment` on the
group for the signed-in principal, checked when the button is used.

Error codes: `ApplicationDoesNotExistException`, `DeploymentGroupDoesNotExistException`,
`DeploymentConfigDoesNotExistException`, `DeploymentDoesNotExistException`,
`RevisionDoesNotExistException`, `InstanceIdNotRegisteredException` (400),
`NameConflictException`, `InvalidNameException`, `InvalidOperationException` (400),
`DeploymentLimitExceededException`, `DeploymentIsNotInReadyStateException`,
`DeploymentAlreadyCompletedException`, `InvalidLifecycleEventHookExecutionIdException` (400),
`InternalErrorException` (500). Auth failures return 400 with
`InvalidClientTokenId`, `SignatureDoesNotMatch` or `MissingAuthenticationTokenException`.

## Example

```bash
export AWS_ENDPOINT_URL=http://localhost:9390
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE
export AWS_SECRET_ACCESS_KEY=dev-only-not-for-production
export AWS_DEFAULT_REGION=us-east-1

aws deploy create-application --application-name shop
aws deploy create-deployment-group --application-name shop --deployment-group-name prod \
    --deployment-config-name CodeDeployDefault.OneAtATime --service-role-arn arn:aws:iam::123456789012:role/deploy
aws deploy create-deployment --application-name shop --deployment-group-name prod \
    --revision '{"revisionType":"AppSpecContent","appSpecContent":{"content":"version: 0.0"}}'
aws deploy list-deployments --application-name shop --deployment-group-name prod
```
