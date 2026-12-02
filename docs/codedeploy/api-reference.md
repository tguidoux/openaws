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
