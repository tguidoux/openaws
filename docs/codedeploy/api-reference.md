# API reference

OpenCodeDeploy serves the AWS CodeDeploy API on one port (default `9390`) using the AWS JSON 1.1
protocol: the action is selected by the `X-Amz-Target: OpenCodeDeploy.<Action>` header and the
parameters are a JSON body. Every request must be signed with SigV4 using the signing name
**`codedeploy`** (what the AWS SDKs do).

## Operations

| Operation | Notes |
|-----------|-------|
| CreateApplication / GetApplication / UpdateApplication / DeleteApplication / ListApplications | Applications group deployment groups and deployments |
| CreateDeploymentGroup / GetDeploymentGroup / UpdateDeploymentGroup / DeleteDeploymentGroup / ListDeploymentGroups | Deployment groups select instances by tag filters and carry a deployment configuration |
| CreateDeploymentConfig / GetDeploymentConfig / DeleteDeploymentConfig / ListDeploymentConfigs | Custom configurations; the `CodeDeployDefault.*` built-ins are preinstalled |
| CreateDeployment / GetDeployment / StopDeployment / ListDeployments / BatchGetDeployments | Deployments run the full lifecycle event list per instance |
| GetDeploymentTarget / ListDeploymentTargets / ListDeploymentInstances | Per-instance state and lifecycle events |
| PutLifecycleEventHookExecutionStatus | Records a lifecycle event result (Succeeded / Failed) for an instance |
| RegisterApplicationRevision / GetApplicationRevision / ListApplicationRevisions | Revisions are S3, GitHub, String or AppSpecContent locations |
| TagResource / UntagResource / ListTagsForResource | Tags on application, deployment group and deployment config ARNs |

Notes:

- IDs are prefixed hex strings (`app-…`, `dg-…`, `dc-…`, `d-…`), ARNs use
  `arn:aws:codedeploy:{region}:{account}:application:{name}` and
  `…:application:{app}:deploymentgroup:{group}`.
- `CreateDeployment` starts the deployment immediately. Each selected instance gets the in-place
  lifecycle event list (`ApplicationStop`, `DownloadBundle`, `BeforeInstall`, `Install`,
  `AfterInstall`, `ApplicationStart`, `ValidateService`); the server ticker advances events and
  batches, respecting the deployment configuration's minimum healthy hosts. A deployment group
  with no matching instances deploys to a single simulated instance.
- `PutLifecycleEventHookExecutionStatus` with `Status: Failed` fails the instance and the
  deployment, like a real deployment script failure.
- `StopDeployment` stops an in-progress deployment and marks its pending instances failed.
- Deleting an application deletes its deployment groups and deployments; deleting a deployment
  group deletes its deployments.
- The built-in `CodeDeployDefault.*` configurations cannot be deleted.
- Not implemented: GitHub/EC2/ECS/Lambda integrations, on-premises onboarding calls
  (`RegisterOnPremisesInstance`, ...), `CreateCloudFormationDeployment`, `GetOnPremisesInstance`,
  blue/green deployments and `ContinueDeployment`.

Error codes: `ApplicationDoesNotExistException`, `DeploymentGroupDoesNotExistException`,
`DeploymentConfigDoesNotExistException`, `DeploymentDoesNotExistException`,
`RevisionDoesNotExistException`, `InstanceIdNotRegisteredException` (400),
`NameConflictException`, `InvalidNameException`, `InvalidOperationException` (400),
`DeploymentLimitExceededException`, `InternalErrorException` (500). Auth failures return 400 with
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
