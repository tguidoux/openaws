# OpenECR API Reference

OpenECR serves two APIs on the same port:

1. the **AWS ECR API** (AWS JSON 1.1): `POST /` with
   `X-Amz-Target: AmazonEC2ContainerRegistry_V20150921.<Action>` and a JSON body, signed with
   SigV4 (service `ecr`);
2. the **OCI Distribution API** under `/v2/`, authenticated by the ECR authorization token
   (HTTP Basic `AWS:<token>`), which is what `docker login / push / pull` use.

## ECR actions

### Repositories

| Action | Notes |
|--------|-------|
| `CreateRepository` | `imageTagMutability`, `imageScanningConfiguration`, `encryptionConfiguration`, `tags` |
| `DescribeRepositories` | `repositoryNames`, `maxResults`, `nextToken` |
| `DeleteRepository` | `force` deletes the images too |
| `PutImageTagMutability` | `MUTABLE` or `IMMUTABLE` |
| `PutImageScanningConfiguration` | `scanOnPush` |
| `TagResource` / `UntagResource` / `ListTagsForResource` | repository ARN tags |

### Images

| Action | Notes |
|--------|-------|
| `PutImage` | `imageManifest`, `imageTag`, `imageDigest`, `imageManifestMediaType`; enforces tag immutability (`ImageTagAlreadyExistsException`) |
| `ListImages` | `filter.tagStatus`, `filter.tagPrefixList`, `maxResults`, `nextToken` |
| `DescribeImages` | full image details (tags, size, pushed at) |
| `BatchGetImage` | `imageIds`, `acceptedMediaTypes`; per-image failures |
| `BatchDeleteImage` | by digest or tag; per-image failures |
| `BatchCheckLayerAvailability` | `layerDigests` |
| `GetDownloadUrlForLayer` | `layerDigest` |
| `StartImageScan` / `DescribeImageScanFindings` | stored state: COMPLETE with empty findings (no real scanner) |

### Authorization

| Action | Notes |
|--------|-------|
| `GetAuthorizationToken` | returns the HMAC-signed token used as the `docker login` password (12h, `ecr.authTokenTtlHours`) |

### Policies

| Action | Notes |
|--------|-------|
| `SetRepositoryPolicy` / `GetRepositoryPolicy` / `DeleteRepositoryPolicy` | resource policy, evaluated by OpenIAM |
| `PutRegistryPolicy` / `GetRegistryPolicy` / `DeleteRegistryPolicy` | registry policy |
| `PutReplicationConfiguration` / `DescribeRegistry` | replication configuration (stored only) |
| `GetRegistryScanningConfiguration` / `PutRegistryScanningConfiguration` | registry scan type and rules |

### Lifecycle

| Action | Notes |
|--------|-------|
| `PutLifecyclePolicy` / `GetLifecyclePolicy` / `DeleteLifecyclePolicy` | rules: `tagStatus` (tagged/untagged/any), `tagPrefixList`/`tagPatternList`, `countType` (`imageCountMoreThan`/`sinceImagePushed`), action `expire` |
| `StartLifecyclePolicyPreview` / `GetLifecyclePolicyPreview` | evaluates the policy without deleting |

A background evaluator applies lifecycle policies every `ecr.lifecycleIntervalSeconds`.

### Pull-through cache

| Action | Notes |
|--------|-------|
| `CreatePullThroughCacheRule` | `ecrRepositoryPrefix`, `upstreamRegistryUrl`, `credentialArn` |
| `DescribePullThroughCacheRules` | all or by prefix |
| `UpdatePullThroughCacheRule` | `credentialArn` |
| `DeletePullThroughCacheRule` | |
| `ValidatePullThroughCacheRule` | checks the upstream exposes the OCI Distribution API |

Pulling `<prefix>/<upstream-repo>:<tag>` lazily creates the repository and fetches the manifest
and blobs from the upstream registry.

### Uploads (legacy ECR layer API)

| Action | Notes |
|--------|-------|
| `InitiateLayerUpload` | starts a session |
| `UploadLayerPart` | `partNumber`, binary body |
| `CompleteLayerUpload` | `layerDigests`; verifies the digest |
| `GetDownloadUrlForLayer` | download URL of a layer |

## OCI Distribution endpoint (`/v2/`)

Authenticated with the ECR authorization token: HTTP Basic `AWS:<token>` (the password from
`aws ecr get-login-password`) or `Authorization: Bearer <token>` (from `GET /v2/token`). The token is
bound to the access key (and STS session token) that called `GetAuthorizationToken` and expires after
`ecr.authTokenTtlHours` or with the temporary credentials, whichever comes first. Every request checks
that the access key still exists (deleting a key revokes its tokens) and, with OpenIAM, authorizes the
request for that caller (see [IAM](#iam)). Denied requests return `403` with the OCI `DENIED` code.

| Endpoint | Methods | Notes |
|----------|---------|-------|
| `/v2/` | GET | version check (`Docker-Distribution-API-Version: registry/2.0`) |
| `/v2/token` | GET | Bearer token flow |
| `/v2/_catalog` | GET | repository list |
| `/v2/<name>/tags/list` | GET | tags of a repository |
| `/v2/<name>/manifests/<ref>` | GET, HEAD, PUT, DELETE | by tag or digest; Docker schema2, manifest lists, OCI manifest and index |
| `/v2/<name>/blobs/<digest>` | GET, HEAD, DELETE | content-addressed blobs |
| `/v2/<name>/blobs/uploads/` | POST | monolithic (`?digest=`) or chunked session; `?mount=&from=` cross-repo mount |
| `/v2/<name>/blobs/uploads/<id>` | PATCH, PUT, DELETE | chunked upload (`?digest=` completes) |

Errors use the OCI Distribution error format: `{"errors":[{"code","message"}]}` with the
registry error codes (`UNAUTHORIZED`, `NAME_UNKNOWN`, `MANIFEST_UNKNOWN`, `BLOB_UNKNOWN`,
`DIGEST_INVALID`, `MANIFEST_INVALID`, ...).

## Error codes

The ECR actions return the AWS error codes: `RepositoryNotFoundException`,
`RepositoryAlreadyExistsException`, `ImageNotFoundException`, `ImageTagAlreadyExistsException`,
`InvalidParameterException`, `ValidationException`, `RepositoryPolicyNotFoundException`,
`LifecyclePolicyNotFoundException`, `ScanNotFoundException`, `LimitExceededException`, ...

## IAM

With `openaws.iam.url` set, every action is authorized as `ecr:<Action>` on
`arn:aws:ecr:<region>:<account>:repository/<name>` (registry-level actions on `*`), with the
repository policy as the resource-based policy and the repository tags as
`aws:ResourceTag/<key>`. The `/v2/` endpoint resolves the caller the authorization token is bound
to and authorizes each registry request the same way, on the repository ARN with its policy and tags:

| Registry request | ECR action |
|------------------|------------|
| `GET /v2/` | none (a valid token is enough) |
| `GET /v2/_catalog` | `ecr:DescribeRepositories` (only allowed repositories are listed) |
| `GET /v2/<name>/tags/list` | `ecr:ListImages` |
| `GET`, `HEAD /v2/<name>/manifests/<ref>` | `ecr:BatchGetImage` |
| `PUT /v2/<name>/manifests/<ref>` | `ecr:PutImage` |
| `DELETE /v2/<name>/manifests/<ref>`, `DELETE /v2/<name>/blobs/<digest>` | `ecr:BatchDeleteImage` |
| `GET /v2/<name>/blobs/<digest>` | `ecr:GetDownloadUrlForLayer` |
| `HEAD /v2/<name>/blobs/<digest>` | `ecr:BatchCheckLayerAvailability` |
| `POST /v2/<name>/blobs/uploads/` | `ecr:InitiateLayerUpload` (+ `ecr:UploadLayerPart`, `ecr:CompleteLayerUpload` with `?digest=`; + `ecr:BatchGetImage`, `ecr:GetDownloadUrlForLayer` on the `from` repository for `?mount=`) |
| `PATCH /v2/<name>/blobs/uploads/<id>` | `ecr:UploadLayerPart` |
| `PUT /v2/<name>/blobs/uploads/<id>?digest=` | `ecr:CompleteLayerUpload` (+ `ecr:UploadLayerPart` with a body) |
| `DELETE /v2/<name>/blobs/uploads/<id>` | `ecr:InitiateLayerUpload` |

`DELETE /v2/<name>/blobs/<digest>` is refused (`405 UNSUPPORTED`) while an image still references the
blob: blobs are shared by every repository. See [docs/iam/api-reference.md](../iam/api-reference.md).
