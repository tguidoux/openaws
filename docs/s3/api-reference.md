# OpenS3 API reference

OpenS3 implements the [Amazon S3 REST API](https://docs.aws.amazon.com/AmazonS3/latest/API/API_Operations_Amazon_Simple_Storage_Service.html)
(restXml). Operation names, XML element names, headers and error codes match AWS, so the AWS CLI and SDKs work
unchanged.

## Endpoint and addressing

| Style | Example |
|-------|---------|
| Path-style (always on) | `http://localhost:9410/my-bucket/path/to/key` |
| Virtual-hosted-style (`s3.baseDomains`) | `http://my-bucket.s3.example.com/path/to/key` |

Requests are signed with SigV4 for the `s3` service and the configured region. Supported payload modes
(`x-amz-content-sha256`): a hex SHA-256 (verified while the body streams), `UNSIGNED-PAYLOAD`,
`STREAMING-AWS4-HMAC-SHA256-PAYLOAD`, `STREAMING-AWS4-HMAC-SHA256-PAYLOAD-TRAILER` and
`STREAMING-UNSIGNED-PAYLOAD-TRAILER` (aws-chunked, every chunk and trailer signature is verified). Presigned
URLs (query-string SigV4, up to 7 days) are accepted. CORS preflight (`OPTIONS`) requests are not
authenticated, like AWS.

## Operations

### Buckets

| Operation | Request | Notes |
|-----------|---------|-------|
| ListBuckets | `GET /` | `prefix`, `max-buckets`, `continuation-token` |
| CreateBucket | `PUT /{bucket}` | `LocationConstraint` must be the server region |
| HeadBucket | `HEAD /{bucket}` | `x-amz-bucket-region` |
| DeleteBucket | `DELETE /{bucket}` | `BucketNotEmpty` while versions or uploads remain |
| GetBucketLocation | `GET /{bucket}?location` | empty for us-east-1 |
| Get/PutBucketVersioning | `/{bucket}?versioning` | `Enabled` / `Suspended` (MFA delete not supported) |
| Get/Put/DeleteBucketTagging | `/{bucket}?tagging` | up to 50 tags |
| Get/Put/DeleteBucketPolicy | `/{bucket}?policy` | validated IAM policy, enforced by OpenIAM |
| Get/Put/DeleteBucketCors | `/{bucket}?cors` | applied to preflight and actual requests |
| GetBucketAcl / PutBucketAcl | `/{bucket}?acl` | owner FULL_CONTROL; only `private` canned ACL accepted |
| GetBucketOwnershipControls | `GET /{bucket}?ownershipControls` | `BucketOwnerEnforced` |
| GetBucketEncryption | `GET /{bucket}?encryption` | `AES256` |
| GetPublicAccessBlock | `GET /{bucket}?publicAccessBlock` | `NoSuchPublicAccessBlockConfiguration` |

### Listings

| Operation | Request | Notes |
|-----------|---------|-------|
| ListObjects | `GET /{bucket}` | `prefix`, `delimiter`, `marker`, `max-keys`, `encoding-type=url` |
| ListObjectsV2 | `GET /{bucket}?list-type=2` | `continuation-token`, `start-after`, `fetch-owner` |
| ListObjectVersions | `GET /{bucket}?versions` | `key-marker`, `version-id-marker`; versions and delete markers |
| ListMultipartUploads | `GET /{bucket}?uploads` | `key-marker`, `upload-id-marker`, `delimiter` |

### Objects

| Operation | Request | Notes |
|-----------|---------|-------|
| PutObject | `PUT /{bucket}/{key}` | metadata (`x-amz-meta-*`, `Content-*`, `Cache-Control`, `Expires`), `x-amz-tagging`, `Content-MD5`, checksums, `If-None-Match: *`, `If-Match` |
| GetObject | `GET /{bucket}/{key}` | `versionId`, `Range`, `partNumber`, `If-*` preconditions, `response-*` overrides, `x-amz-checksum-mode` |
| HeadObject | `HEAD /{bucket}/{key}` | same as GetObject without body |
| DeleteObject | `DELETE /{bucket}/{key}` | `versionId`; delete markers on versioned buckets; `If-Match` |
| DeleteObjects | `POST /{bucket}?delete` | up to 1000 keys, `Quiet` |
| CopyObject | `PUT /{bucket}/{key}` + `x-amz-copy-source` | `x-amz-metadata-directive`, `x-amz-tagging-directive`, `x-amz-copy-source-if-*`, `x-amz-checksum-algorithm` |
| Get/Put/DeleteObjectTagging | `/{bucket}/{key}?tagging` | up to 10 tags, `versionId` |
| GetObjectAttributes | `GET /{bucket}/{key}?attributes` | `ETag`, `Checksum`, `ObjectParts`, `StorageClass`, `ObjectSize` |
| GetObjectAcl / PutObjectAcl | `/{bucket}/{key}?acl` | owner FULL_CONTROL |

### Multipart uploads

| Operation | Request | Notes |
|-----------|---------|-------|
| CreateMultipartUpload | `POST /{bucket}/{key}?uploads` | `x-amz-checksum-algorithm`, `x-amz-checksum-type` (`COMPOSITE` / `FULL_OBJECT`) |
| UploadPart | `PUT /{bucket}/{key}?partNumber=N&uploadId=ID` | parts 1-10000, ≥ 5 MiB except the last |
| UploadPartCopy | same + `x-amz-copy-source` | `x-amz-copy-source-range` |
| CompleteMultipartUpload | `POST /{bucket}/{key}?uploadId=ID` | ETag `<md5-of-md5s>-N`, composite or full-object checksum |
| AbortMultipartUpload | `DELETE /{bucket}/{key}?uploadId=ID` | |
| ListParts | `GET /{bucket}/{key}?uploadId=ID` | `part-number-marker`, `max-parts` |

## Checksums

`x-amz-checksum-{crc32,crc32c,crc64nvme,sha1,sha256}` headers, `x-amz-sdk-checksum-algorithm`, and trailing
checksums announced with `x-amz-trailer` are verified and stored (`BadDigest` on mismatch). They are returned
with `x-amz-checksum-mode: ENABLED`, in listings (`ChecksumAlgorithm`, `ChecksumType`) and by
`GetObjectAttributes`.

## Errors

Errors are XML documents:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message>
<Key>photo.jpg</Key><Resource>/my-bucket/photo.jpg</Resource><RequestId>4442587FB7D0A2F9</RequestId><HostId>4442587FB7D0A2F9</HostId></Error>
```

| Code | Status |
|------|--------|
| `AccessDenied`, `SignatureDoesNotMatch`, `InvalidAccessKeyId` / `InvalidClientTokenId` | 403 |
| `NoSuchBucket`, `NoSuchKey`, `NoSuchVersion`, `NoSuchUpload`, `NoSuchTagSet`, `NoSuchBucketPolicy`, `NoSuchCORSConfiguration` | 404 |
| `BucketAlreadyOwnedByYou`, `BucketNotEmpty` | 409 |
| `PreconditionFailed` | 412 |
| `InvalidRange` | 416 |
| `InvalidArgument`, `InvalidBucketName`, `InvalidPart`, `InvalidPartOrder`, `EntityTooSmall`, `EntityTooLarge`, `BadDigest`, `InvalidDigest`, `MalformedXML`, `MalformedPolicy`, `InvalidTag`, `KeyTooLongError`, `XAmzContentSHA256Mismatch`, `IncompleteBody` | 400 |
| `MethodNotAllowed` | 405 |
| `NotImplemented` | 501 |

## IAM actions (OpenIAM)

With `openaws.iam.url` set, each request is authorized as the AWS IAM action on the bucket ARN
(`arn:aws:s3:::<bucket>`) or object ARN (`arn:aws:s3:::<bucket>/<key>`), with the bucket policy as the
resource-based policy. Notable mappings: `ListObjects*`/`HeadBucket` → `s3:ListBucket`, `ListObjectVersions` →
`s3:ListBucketVersions`, `HeadObject` → `s3:GetObject`, `CopyObject` and every multipart write →
`s3:PutObject`, `ListParts` → `s3:ListMultipartUploadParts`, `DeleteObjects` → `s3:DeleteObject`, `ListBuckets`
→ `s3:ListAllMyBuckets`; reads and deletes with `versionId` use the `...Version` actions
(`s3:GetObjectVersion`, `s3:DeleteObjectVersion`, ...). `CopyObject` and `UploadPartCopy` also require
`s3:GetObject` (`s3:GetObjectVersion` when the copy source has a `versionId`) on the `x-amz-copy-source` object,
evaluated with the source bucket's policy. Condition keys: `s3:prefix`, `s3:delimiter`,
`s3:max-keys`, `s3:VersionId`, `s3:x-amz-copy-source`, `s3:x-amz-metadata-directive`,
`s3:x-amz-storage-class`, `s3:x-amz-content-sha256`, `s3:authType`, `s3:signatureversion`. OpenIAM ships the
`AmazonS3FullAccess` and `AmazonS3ReadOnlyAccess` managed policies.

## Not implemented

Lifecycle, replication, static website hosting, server access logging, event notifications, Object Lock
(retention, legal hold), SSE-C / SSE-KMS, S3 Select, restore, torrent, browser-based POST uploads and S3
Express directory buckets return `501 NotImplemented`.
