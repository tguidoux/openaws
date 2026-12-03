# API reference

OpenFlags serves three APIs on one port (default `9370`). AppConfig and AppConfigData use the AWS
`restJson1` protocol: the operation is selected by HTTP method and path, and errors carry the code in the
`X-Amzn-ErrorType` header with a `{"Message": ...}` body. Every request except the SDK endpoints must be
signed with SigV4 using the signing name **`appconfig`** (what the AWS SDKs do for both services).

## AppConfig (control plane)

| Operation | Method and path |
|-----------|-----------------|
| CreateApplication | `POST /applications` |
| ListApplications | `GET /applications` |
| GetApplication / UpdateApplication / DeleteApplication | `GET` / `PATCH` / `DELETE /applications/{ApplicationId}` |
| CreateEnvironment / ListEnvironments | `POST` / `GET /applications/{ApplicationId}/environments` |
| GetEnvironment / UpdateEnvironment / DeleteEnvironment | `GET` / `PATCH` / `DELETE /applications/{ApplicationId}/environments/{EnvironmentId}` |
| CreateConfigurationProfile / ListConfigurationProfiles | `POST` / `GET /applications/{ApplicationId}/configurationprofiles` |
| Get/Update/DeleteConfigurationProfile | `GET` / `PATCH` / `DELETE /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}` |
| ValidateConfiguration | `POST .../configurationprofiles/{ConfigurationProfileId}/validators?configuration_version=` |
| CreateHostedConfigurationVersion / ListHostedConfigurationVersions | `POST` / `GET .../configurationprofiles/{id}/hostedconfigurationversions` |
| Get/DeleteHostedConfigurationVersion | `GET` / `DELETE .../hostedconfigurationversions/{VersionNumber}` |
| CreateDeploymentStrategy / ListDeploymentStrategies | `POST` / `GET /deploymentstrategies` |
| Get/UpdateDeploymentStrategy | `GET` / `PATCH /deploymentstrategies/{DeploymentStrategyId}` |
| DeleteDeploymentStrategy | `DELETE /deployementstrategies/{DeploymentStrategyId}` (AWS spelling; `/deploymentstrategies/` also accepted) |
| StartDeployment / ListDeployments | `POST` / `GET /applications/{ApplicationId}/environments/{EnvironmentId}/deployments` |
| GetDeployment / StopDeployment | `GET` / `DELETE .../deployments/{DeploymentNumber}` (`Allow-Revert: true` reverts a completed deployment) |
| GetConfiguration (deprecated) | `GET /applications/{Application}/environments/{Environment}/configurations/{Configuration}?client_id=` |
| TagResource / UntagResource / ListTagsForResource | `POST` / `DELETE` / `GET /tags/{ResourceArn}` |

Notes:

- IDs are 7-character lowercase alphanumeric strings, ARNs use `arn:aws:appconfig:{region}:{account}:...`.
- `CreateHostedConfigurationVersion` takes the raw content as the body, with `Content-Type`,
  `Description`, `VersionLabel` and `Latest-Version-Number` (optimistic locking) headers; the response
  echoes the content with `Version-Number` and friends as headers. Content is limited to 2 MB.
- Feature flag profiles validate content against the [flag document format](targeting.md); `JSON_SCHEMA`
  validators run on every profile. `LAMBDA` validators, KMS and non-hosted `LocationUri`s are rejected.
- Deleting an application requires deleting its environments and profiles first; deleting a profile
  requires deleting its versions. Like AppConfig, a version served to an environment can be deleted: it leaves the
  control plane and environments keep serving it until the next deployment.
- List operations accept `max_results` (max 50) and `next_token`.
- `GetAccountSettings`, `UpdateAccountSettings` and extensions are not implemented.

Error codes: `BadRequestException` (400, with `Reason: InvalidConfiguration` for invalid content),
`ResourceNotFoundException` (404, with `ResourceName`), `ConflictException` (409),
`PayloadTooLargeException` (413), `InternalServerException` (500). Auth failures return 403 with
`MissingAuthenticationTokenException`, `InvalidClientTokenId`, `SignatureDoesNotMatch` or
`InvalidSignatureException`.

## AppConfigData (data plane)

| Operation | Method and path |
|-----------|-----------------|
| StartConfigurationSession | `POST /configurationsessions` with `ApplicationIdentifier`, `EnvironmentIdentifier`, `ConfigurationProfileIdentifier` (IDs or names) and optional `RequiredMinimumPollIntervalInSeconds` (15-86400) |
| GetLatestConfiguration | `GET /configuration?configuration_token=` |

Tokens are signed with `flags.serverSecret` (no server-side session state) and expire after 24 hours of
inactivity. `GetLatestConfiguration` returns the configuration with `Next-Poll-Configuration-Token`,
`Next-Poll-Interval-In-Seconds`, `Content-Type` and `Version-Label` headers, or an empty body when the
client already has the deployed version. Feature flag profiles return the flag values for the environment
(see [concepts.md](concepts.md#how-flags-are-served)).

## OpenFlags extension API (`/openflags/v1`)

JSON in and out, SigV4-signed (signing name `appconfig`), errors in the same restJson1 format.
`{app}`, `{env}` and `{profile}` accept IDs or names.

| Method and path | Description |
|-----------------|-------------|
| `GET /openflags/v1/applications/{app}/profiles/{profile}/flags` | Latest flag document: `{versionNumber, document}` |
| `PUT /openflags/v1/applications/{app}/profiles/{profile}/flags` | Replace the document: `{document, description}` → new version |
| `PUT .../flags/{flag}` | Create or replace one flag: `{definition, value}` → new version |
| `DELETE .../flags/{flag}` | Delete one flag → new version |
| `POST .../flags/{flag}/toggle` | `{enabled, environment?, deploy?, deploymentStrategyId?}`: turn a flag on/off (in one environment when set) and optionally deploy it there |
| `POST /openflags/v1/applications/{app}/environments/{env}/profiles/{profile}/publish` | Deploy `{versionNumber?, deploymentStrategyId?, description?}` (defaults: latest version, `OpenFlags.Instant`) |
| `GET /openflags/v1/applications/{app}/profiles/{profile}/diff?from=&to=` | Flag-level and line diff between two versions (`from=0`: empty) |
| `POST /openflags/v1/evaluate` | Server-side evaluation: `{application, environment, profile, attributes, flags?, useLatest?, forcedVariations?}` |
| `GET /openflags/v1/payload/{app}/{env}/{profile}` | Compiled SDK payload (same as the SDK endpoint, SigV4 instead of an SDK key) |
| `GET` / `POST /openflags/v1/applications/{app}/sdkkeys` | List / create SDK keys (`{environment, profile, description}`; the key is returned once) |
| `DELETE /openflags/v1/applications/{app}/sdkkeys/{id}` | Revoke an SDK key |
| `GET /openflags/v1/audit?application=&resource=&limit=` | Audit events, newest first |

Every write returns `{applicationId, configurationProfileId, versionNumber, description, deployment?}`.

### SDK endpoints (SDK key, no SigV4)

| Method and path | Description |
|-----------------|-------------|
| `GET /openflags/v1/sdk/{sdkKey}` | Compiled flags of the key's environment (`?format=appconfig` for flag value objects instead of GrowthBook truthy values). `ETag` / `If-None-Match` → `304`. |
| `GET /api/features/{sdkKey}` | Same payload on the path GrowthBook SDKs use. |
| `POST /openflags/v1/sdk/{sdkKey}/evaluate` | Remote evaluation: `{attributes, flags?}` |

CORS is enabled for these endpoints (`flags.corsAllowedOrigins`, default any origin). Unknown or revoked
keys return `401 UnauthorizedException`. See [sdk.md](sdk.md).

## Metrics

| Metric | Labels |
|--------|--------|
| `openflags_api_requests_total` | `action`, `outcome` |
| `openflags_evaluations_total` | `flag`, `source` |
| `openflags_configuration_polls_total` | `api` (`appconfigdata`, `sdk`, `payload`), `outcome` (`changed`, `unchanged`) |
