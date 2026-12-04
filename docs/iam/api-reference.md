# OpenIAM API reference

OpenIAM speaks the AWS **Query protocol** on one endpoint (default `http://localhost:9380`) for both
services:

| Service | `Version` | SigV4 scope | XML namespace |
|---------|-----------|-------------|---------------|
| IAM | `2010-05-08` | `iam` | `https://iam.amazonaws.com/doc/2010-05-08/` |
| STS | `2011-06-15` | `sts` | `https://sts.amazonaws.com/doc/2011-06-15/` |

Requests are `POST /` with a form-encoded body (`Action=CreateUser&Version=2010-05-08&UserName=...`).
Responses are `<ActionResponse><ActionResult>...</ActionResult><ResponseMetadata>...` XML; errors are
`<ErrorResponse><Error><Type>Sender</Type><Code>...</Code><Message>...</Message></Error>...`. Policy
documents in responses are URL-encoded, as on AWS. The AWS CLI and SDKs work unchanged
(`AWS_ENDPOINT_URL_IAM`, `AWS_ENDPOINT_URL_STS`).

## IAM actions

Every IAM action is authorized as `iam:<Action>` on the entity ARN it targets
(`arn:aws:iam::<account>:user/<path><name>`, `group/...`, `role/...`, `policy/...`, `instance-profile/...`) or `*`
for listings (`ListInstanceProfilesForRole` is authorized on the role ARN).

| Area | Actions |
|------|---------|
| Users | `CreateUser`, `GetUser`, `UpdateUser`, `DeleteUser`, `ListUsers`, `TagUser`, `UntagUser`, `ListUserTags`, `PutUserPermissionsBoundary`, `DeleteUserPermissionsBoundary` |
| Groups | `CreateGroup`, `GetGroup`, `UpdateGroup`, `DeleteGroup`, `ListGroups`, `ListGroupsForUser`, `AddUserToGroup`, `RemoveUserFromGroup` |
| Roles | `CreateRole`, `GetRole`, `UpdateRole`, `UpdateRoleDescription`, `UpdateAssumeRolePolicy`, `DeleteRole`, `ListRoles`, `TagRole`, `UntagRole`, `ListRoleTags`, `PutRolePermissionsBoundary`, `DeleteRolePermissionsBoundary` |
| Instance profiles | `CreateInstanceProfile`, `GetInstanceProfile`, `DeleteInstanceProfile`, `ListInstanceProfiles`, `ListInstanceProfilesForRole`, `AddRoleToInstanceProfile`, `RemoveRoleFromInstanceProfile`, `TagInstanceProfile`, `UntagInstanceProfile`, `ListInstanceProfileTags` |
| Access keys | `CreateAccessKey`, `UpdateAccessKey`, `DeleteAccessKey`, `ListAccessKeys`, `GetAccessKeyLastUsed` |
| Managed policies | `CreatePolicy`, `GetPolicy`, `DeletePolicy`, `ListPolicies`, `CreatePolicyVersion`, `GetPolicyVersion`, `DeletePolicyVersion`, `ListPolicyVersions`, `SetDefaultPolicyVersion`, `TagPolicy`, `UntagPolicy`, `ListPolicyTags`, `ListEntitiesForPolicy` |
| Attachments | `AttachUserPolicy`, `DetachUserPolicy`, `ListAttachedUserPolicies`, `AttachGroupPolicy`, `DetachGroupPolicy`, `ListAttachedGroupPolicies`, `AttachRolePolicy`, `DetachRolePolicy`, `ListAttachedRolePolicies` |
| Inline policies | `PutUserPolicy`, `GetUserPolicy`, `DeleteUserPolicy`, `ListUserPolicies`, `PutGroupPolicy`, `GetGroupPolicy`, `DeleteGroupPolicy`, `ListGroupPolicies`, `PutRolePolicy`, `GetRolePolicy`, `DeleteRolePolicy`, `ListRolePolicies` |
| OIDC providers | `CreateOpenIDConnectProvider`, `GetOpenIDConnectProvider`, `ListOpenIDConnectProviders`, `DeleteOpenIDConnectProvider`, `AddClientIDToOpenIDConnectProvider`, `RemoveClientIDFromOpenIDConnectProvider`, `UpdateOpenIDConnectProviderThumbprint`, `TagOpenIDConnectProvider`, `UntagOpenIDConnectProvider`, `ListOpenIDConnectProviderTags`, `PutOpenIDConnectProviderJWKS` (openaws extension) |
| Simulation | `SimulatePrincipalPolicy`, `SimulateCustomPolicy` |
| Account | `GetAccountSummary`, `ListAccountAliases` |

Limits follow AWS quotas: 2 access keys per user, 5 versions per managed policy, 20 attached managed
policies per entity, 10 groups per user, 50 tags per entity, policy documents up to 10 240 characters,
session policies up to 2 048 characters, 1 role per instance profile. Error codes: `NoSuchEntity`, `EntityAlreadyExists`,
`DeleteConflict`, `LimitExceeded`, `MalformedPolicyDocument`, `ValidationError`, `InvalidInput`,
`AccessDenied`.

### Instance profiles

Instance profile ARNs are `arn:aws:iam::<account>:instance-profile/<path><name>` and their IDs start with `AIPA`.
`InstanceProfile` results carry `Path`, `InstanceProfileName`, `InstanceProfileId`, `Arn`, `CreateDate`, `Tags` and
`Roles` (full role shapes). As on AWS, a profile holds at most one role (`LimitExceeded`), `DeleteInstanceProfile`
fails with `DeleteConflict` while it still has a role, and `DeleteRole` fails with `DeleteConflict` while the role
is in an instance profile (remove it with `RemoveRoleFromInstanceProfile` first, as Terraform's `aws_iam_role` does
through `ListInstanceProfilesForRole`). Terraform `aws_iam_role` and `aws_iam_instance_profile` work unchanged.

### OpenID Connect providers

Provider ARNs are `arn:aws:iam::<account>:oidc-provider/<issuer without https://>`. `Url` must start with
`https://`; `ClientIDList` holds the accepted audiences (up to 100) and `ThumbprintList` up to 5 SHA-1 thumbprints.
Error codes: `EntityAlreadyExists` (URL taken), `NoSuchEntity`, `InvalidInput`, `ValidationError`, `LimitExceeded`.

The signing keys are fetched like on AWS from `{Url}/.well-known/openid-configuration` and its `jwks_uri` (HTTPS,
1 MiB limit, cached 15 minutes, refetched at most once a minute for an unknown `kid`). The issuer certificate must
chain to the system roots or have one of the provider thumbprints in its chain.

**`PutOpenIDConnectProviderJWKS`** (openaws extension, authorized as `iam:PutOpenIDConnectProviderJWKS`):
`OpenIDConnectProviderArn` and `JWKS` (a JSON Web Key Set document) upload the keys of an issuer OpenIAM cannot
reach (`kubectl get --raw /openid/v1/jwks`). Uploaded keys replace fetching; an empty `JWKS` removes them. The
document must have 1-10 keys, each with a `kid`: RSA keys of at least 2048 bits (RS256) or P-256 EC keys (ES256).
Symmetric (`oct`) and other keys are refused with `InvalidInput`.

### AWS managed policies

Built in and attachable as `arn:aws:iam::aws:policy/<name>`: `AdministratorAccess`, `PowerUserAccess`,
`ReadOnlyAccess`, `IAMFullAccess`, `IAMReadOnlyAccess`, `IAMUserChangePassword`, `AmazonSQSFullAccess`,
`AmazonSQSReadOnlyAccess`, `AmazonSSMFullAccess`, `AmazonSSMReadOnlyAccess`, `CloudWatchFullAccess`,
`CloudWatchReadOnlyAccess`, `AWSAppConfigFullAccess`, `AWSAppConfigReadOnlyAccess`,
`OpenTicketsFullAccess`, `OpenTicketsReadOnlyAccess`.

## STS actions

| Action | Notes |
|--------|-------|
| `GetCallerIdentity` | No permission needed. Returns `UserId`, `Account`, `Arn`. |
| `AssumeRole` | Needs an `sts:AssumeRole` Allow in the role trust policy (and, for a grant to the account, in the caller's identity policies). Supports `DurationSeconds` (900 s to the role's `MaxSessionDuration`; 1 h when role chaining), `Policy`/`PolicyArns` (session policies), `Tags` + `TransitiveTagKeys` (`sts:TagSession`), `SourceIdentity` (`sts:SetSourceIdentity`), `ExternalId` (`sts:ExternalId`). Returns `ASIA...` credentials and `AssumedRoleUser` (`arn:aws:sts::<account>:assumed-role/<role>/<session>`). |
| `AssumeRoleWithWebIdentity` | **Unsigned** (the only one). `RoleArn`, `RoleSessionName`, `WebIdentityToken` (an OIDC ID token, at most 16 KiB), `DurationSeconds` (900 s to the role's `MaxSessionDuration`), `Policy`/`PolicyArns`. `ProviderId` is refused. The token's `iss` selects the provider; its signature (RS256/ES256, `kid` required, `alg: none`/HS* refused), `aud` (one of the provider `ClientIDList`), `exp` (60 s skew), `nbf`, `iat` and a lifetime of at most 24 h are checked. The role trust policy must allow `sts:AssumeRoleWithWebIdentity` to `Principal.Federated` = the provider ARN; condition keys `<issuer>:sub`, `:aud`, `:oaud`, `:amr`, `:kubernetes.io/namespace`, `:kubernetes.io/serviceaccount/name`, `aws:FederatedProvider`, `sts:RoleSessionName`. Returns `Credentials`, `SubjectFromWebIdentityToken`, `AssumedRoleUser`, `PackedPolicySize`, `Provider`, `Audience`. Errors: `InvalidIdentityToken`, `ExpiredTokenException`, `IDPCommunicationError`, `AccessDenied`, `Throttling` (60 calls per minute per provider and subject). |
| `GetSessionToken` | Temporary credentials with the permissions of the calling user (or root). |
| `GetFederationToken` | Federated user `arn:aws:sts::<account>:federated-user/<name>`; permissions are the intersection of the user's policies and the session policies (none without a session policy). |

Temporary credentials are sent with the `X-Amz-Security-Token` header (or query parameter). Session tokens are stored as SHA-256 hashes.

## Policy language

Implemented in `pkgs/v1/common/iampolicy` and shared by every service:

- Elements: `Version`, `Id`, `Statement` (object or array), `Sid`, `Effect`, `Principal` / `NotPrincipal`
  (`AWS`, `Service`, `Federated`, `"*"`), `Action` / `NotAction`, `Resource` / `NotResource`, `Condition`.
- Wildcards `*` and `?` in actions (case-insensitive) and resources (per ARN component). Policy
  variables `${aws:username}`, `${aws:userid}`, `${aws:PrincipalTag/<key>}`, `${*}`, `${?}`, `${$}`, and any
  condition key.
- Condition operators: `String{Equals,NotEquals,EqualsIgnoreCase,NotEqualsIgnoreCase,Like,NotLike}`,
  `Numeric{Equals,NotEquals,LessThan,LessThanEquals,GreaterThan,GreaterThanEquals}`,
  `Date{...}` (same suffixes), `Bool`, `BinaryEquals`, `IpAddress`, `NotIpAddress`, `Arn{Equals,Like,NotEquals,NotLike}`,
  `Null`, with the `...IfExists` suffix and the `ForAnyValue:` / `ForAllValues:` set qualifiers.
- Global condition keys: `aws:PrincipalArn`, `aws:PrincipalAccount`, `aws:PrincipalType`, `aws:userid`,
  `aws:username`, `aws:PrincipalTag/<key>`, `aws:PrincipalTagKeys`, `aws:SourceIdentity`,
  `aws:TokenIssueTime`, `aws:MultiFactorAuthPresent`, `aws:SourceIp`, `aws:CurrentTime`, `aws:EpochTime`,
  `aws:SecureTransport`, `aws:UserAgent`, `aws:RequestedRegion`, `aws:ResourceAccount`,
  `aws:ResourceTag/<key>`, `aws:RequestTag/<key>`, `aws:TagKeys`.

### Evaluation

1. An explicit `Deny` in any applicable policy (identity, permissions boundary, session, resource) wins.
2. The account root user is allowed everything in its own account (`AssumeRole` still needs the trust
   policy).
3. Same account: an `Allow` from the identity policies, *within* the permissions boundary and the
   session policies, allows the request; so does a resource-based policy statement that names the
   caller itself (user, role session, `"*"`). A statement naming only the account delegates to the
   identity policies.
4. Cross account: both the identity side and the resource policy must allow.
5. Otherwise the request is implicitly denied. The `AccessDenied` message names the policy type that
   denied it, as on AWS.

## Service actions and resources

With `openaws.iam.url` set, each service authorizes requests as `<prefix>:<Action>`:

| Service | Prefix | Resources (condition keys) |
|---------|--------|----------------------------|
| SQS | `sqs` | `arn:aws:sqs:<region>:<account>:<queue>`; the **queue policy** (`Policy` attribute) is the resource-based policy; queue tags (`aws:ResourceTag/*`); `aws:RequestTag/*` on `CreateQueue` / `TagQueue`. Batch actions are authorized as `SendMessage`, `DeleteMessage`, `ChangeMessageVisibility`. `ListQueues` is on `*`. |
| SSM | `ssm` | `parameter/<name>`, `document/<name>`, `managed-instance/<id>`, `command/<id>`, `session/<id>` (`arn:aws:ssm:<region>:<account>:...`); `GetParameters`/`DeleteParameters` check each name; `SendCommand` checks the document and each instance; resource tags. |
| CloudWatch | `cloudwatch` | Alarm actions (`PutMetricAlarm`, `DescribeAlarms` with `AlarmNames`, `DeleteAlarms`, tagging, ...) on `arn:aws:cloudwatch:<region>:<account>:alarm:<name>`; metric actions on `*` (no resource-level permissions, like AWS); `cloudwatch:namespace` for actions with a `Namespace`. Intakes (Datadog, OTLP, remote_write) require `cloudwatch:PutMetricData`, the Prometheus query API `cloudwatch:GetMetricData`. |
| OpenTickets | `tickets` | `arn:aws:tickets:<region>:<account>:<type>/<id>` for the most specific resource the request names (`issue`, `project`, `cycle`, `webhook`, `label`, `member`, `team`, `workspace`) or `ResourceArn`; resource tags; `aws:RequestTag/*`. |
| OpenFlags | `appconfig` | AppConfig ARNs: `application/<id>`, `.../environment/<id>`, `.../configurationprofile/<id>`, `.../hostedconfigurationversion/<n>`, `deploymentstrategy/<id>`, `.../deployment/<n>`, and `application/<a>/environment/<e>/configuration/<p>` for `StartConfigurationSession`, `GetLatestConfiguration` and `GetConfiguration`. Extension operations are `appconfig:<Operation>` (`PutFlag`, `Publish`, `Evaluate`, `CreateSDKKey`, ...). SDK-key endpoints are not SigV4 and not affected. |
| OpenECR | `ecr` | `arn:aws:ecr:<region>:<account>:repository/<name>`; the **repository policy** (`SetRepositoryPolicy`) is the resource-based policy; repository tags (`aws:ResourceTag/*`); `aws:RequestTag/*` on `CreateRepository` / `TagResource`. Registry-level actions (`DescribeRegistry`, `PutRegistryPolicy`, ...) are on `*`. The `/v2/` registry endpoint is authenticated by the ECR authorization token and authorized per-request as `ecr:BatchGetImage`, `ecr:GetDownloadUrlForLayer`, `ecr:BatchCheckLayerAvailability`, `ecr:InitiateLayerUpload`/`UploadLayerPart`/`CompleteLayerUpload`, `ecr:PutImage` on the repository ARN. |
| OpenIAM | `iam`, `sts` | see above |

Examples:

```json
{"Version": "2012-10-17", "Statement": [
  {"Effect": "Allow", "Action": ["sqs:SendMessage", "sqs:ReceiveMessage", "sqs:DeleteMessage"],
   "Resource": "arn:aws:sqs:*:*:orders-*"},
  {"Effect": "Allow", "Action": "ssm:GetParameter*", "Resource": "arn:aws:ssm:*:*:parameter/app/${aws:username}/*"},
  {"Effect": "Allow", "Action": "cloudwatch:PutMetricData", "Resource": "*",
   "Condition": {"StringEquals": {"cloudwatch:namespace": "MyApp"}}},
  {"Effect": "Allow", "Action": "tickets:*", "Resource": "*",
   "Condition": {"StringEquals": {"aws:ResourceTag/team": "${aws:PrincipalTag/team}"}}},
  {"Effect": "Deny", "Action": "appconfig:StartDeployment", "Resource": "*",
   "Condition": {"StringNotEquals": {"aws:PrincipalTag/role": "release-manager"}}}
]}
```

## Internal API (services → OpenIAM)

Not an AWS API; used by `pkgs/v1/server/iamauth`. Requires `Authorization: Bearer <openaws token>`
(404 without a configured token).

| Endpoint | Body | Response |
|----------|------|----------|
| `POST /openaws/iam/v1/signing-key` | `{"accessKeyId","sessionToken","date","region","service"}` | `{"signingKey": "<hex>", "identity": {...}}` |
| `POST /openaws/iam/v1/authenticate` | `{"accessKeyId","secretAccessKey","sessionToken"}` | `{"identity": {...}}` |

Errors: `{"code": "InvalidClientTokenId" \| "SignatureDoesNotMatch" \| "ExpiredToken" \| ..., "message"}`
with HTTP 4xx. The identity carries the caller ARN, account, type, user ID, access key ID, the
identity-based policy documents, the permissions boundary, session policies and principal tags.
