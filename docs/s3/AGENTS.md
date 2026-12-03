# s3 service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenS3. This service was generated
with `bazel run //tools/scaffold`; read [docs/adding-a-service.md](../adding-a-service.md) for
the conventions every openaws service follows.

## Golden Rules

1. **Search before writing.** Look at how the other services (tickets, flags and ecr are the newest reference)
   solve the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Operation names, XML element names, headers and error codes must match the
   Amazon S3 API reference. The official SDK (`aws-sdk-go-v2/service/s3`) and the AWS CLI must keep working
   unchanged: the `integration/` tests use them.
6. **Keep the service pattern.** Do not remove or rename shared config sections (`requestLogging`, `rateLimit`,
   `auth`, `openaws`, storage backends), chart files (`NOTES.txt`) or examples: `bazel run //tools/services:check`
   enforces them (see "The service pattern" in the root [AGENTS.md](../../AGENTS.md)).

## Project Layout

```
apps/go/s3/
└── server/                 # s3-server binary
    ├── main.go             # Entry point — startup, wiring, background GC, graceful shutdown
    ├── config.go           # ServerConfig struct (config.ConfigI[T])
    ├── config.yaml         # Local dev configuration
    ├── auth_middleware.go  # Shared SigV4 middleware: S3 XML errors, StreamingBody, presigned URLs, OPTIONS exempt
    ├── iam_authorizer.go   # OpenIAM mapper: operation -> s3:<IAM action> on bucket/object ARNs + bucket policy (+ copy source)
    ├── storage.go          # kv + credential stores, object data store, initial buckets/credentials seeding
    ├── handlers/           # S3 REST (restXml) router + operations
    │   ├── handlers.go     # Routing (method + path/vhost + sub-resource), XML errors
    │   ├── buckets.go      # Bucket operations, listings, CORS, ACL/encryption stubs
    │   ├── objects.go      # Put/Get/Head/Delete/Copy object, tagging, attributes
    │   ├── multipart.go    # Multipart uploads
    │   ├── control.go      # S3 Control ListTagsForResource/TagResource/UntagResource on bucket ARNs
    │   ├── body.go         # aws-chunked decoding, checksums, metadata headers, preconditions
    │   ├── xmltypes.go     # Wire XML documents
    │   └── tests/
    ├── integration/        # aws-sdk-go-v2/service/s3 tests behind the real SigV4 middleware (HTTP + HTTPS)
    └── ui/                 # Bucket/object browser on the shared UI base (credentials + metrics included)
pkgs/v1/s3/
├── engine.go               # Engine, options, ARNs
├── models.go               # Bucket, Object (version), Upload, Part
├── buckets.go              # Bucket CRUD, versioning state, tags, policy, CORS
├── objects.go              # Versions, delete markers, copy, tagging, write preconditions
├── list.go                 # ListObjects(V2), ListObjectVersions, ListMultipartUploads, ListParts
├── multipart.go            # Multipart uploads (ETag-N, composite/full-object checksums)
├── checksum.go             # CRC32, CRC32C, CRC64NVME, SHA1, SHA256 + MD5 ETags
├── conditions.go, ranges.go
├── data.go                 # DataStore: memory + filesystem object bodies
├── gc.go                   # Two-phase sweep of unreferenced bodies
└── tests/
deploy/helm/s3/      # Thin Helm chart on openaws-common (all.yaml, NOTES.txt, values, values.prod)
docs/s3/             # This documentation
examples/s3/         # Compose, Kubernetes and quick-start examples
```

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/s3/server:s3-server` |
| Run tests | `bazel test //apps/go/s3/... //pkgs/v1/s3/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service s3` |

## Implementing an Operation

1. Add the route in `route()` (`handlers/handlers.go`): method + sub-resource query parameter. The returned
   operation name is also the rate-limit key and the input of the OpenIAM mapper.
2. Implement the domain logic in `pkgs/v1/s3` (never in the server package), returning `*s3.Error` with the
   AWS error code and HTTP status.
3. Add the XML documents to `handlers/xmltypes.go`, matching the AWS element names exactly (check the SDK
   deserializers in `aws-sdk-go-v2/service/s3/deserializers.go` when in doubt).
4. Map the operation to its IAM action in `iam_authorizer.go` when the names differ (e.g. `HeadObject` →
   `s3:GetObject`).
5. Add a handler test in `handlers/tests` and an SDK-level test in `integration/`.
6. Document it in `docs/s3/api-reference.md`, extend `examples/s3/commands/quick-start.sh`, and add the change
   to `CHANGELOG.md`.

## Service-specific notes

- **REST protocol, not JSON.** Requests are routed by method, path and sub-resource (`?versioning`, `?uploads`,
  `?uploadId=`, `?tagging`, ...). Errors are XML `<Error>` documents with `RequestId` matching
  `x-amz-request-id`; HEAD errors have no body.
- **Bodies are streamed, never buffered.** `auth_middleware.go` sets `StreamingBody`: the shared middleware
  signs with the `X-Amz-Content-Sha256` header and verifies hex hashes while the handler reads the body.
  `STREAMING-*` (aws-chunked) bodies are decoded by `middleware.NewChunkedReader` in `handlers/body.go`, which
  verifies every chunk signature and the trailer signature, and exposes trailing checksums.
- **Bodies are immutable.** Every write stores a new body under a random ID; metadata transactions point
  versions at bodies. Superseded bodies are deleted after the commit; crash leftovers are swept by `RunGC`.
- **Versioning.** Unversioned and suspended buckets write the `null` version; enabled buckets get random
  version IDs. Version keys sort newest-first inside a key (`s3_versions`), and `s3_objects` caches the current
  non-delete-marker version for fast listings.
- **Access control** is SigV4 + OpenIAM + bucket policies. ACLs are disabled (BucketOwnerEnforced): only the
  `private` / `bucket-owner-full-control` canned ACLs are accepted.
- **S3 Control bucket tags.** `handlers/control.go` serves the S3 Control `ListTagsForResource`,
  `TagResource` and `UntagResource` on bucket ARNs (Terraform AWS provider v6 manages `aws_s3_bucket` tags with
  them). `IsControlRequest` (path `/v20180820/` + `x-amz-account-id`) is checked before S3 routing, so the
  SDK's `<account>.` host prefix is never a virtual-hosted bucket. They use the bucket tags of
  Get/Put/DeleteBucketTagging, S3 Control error documents (`<ErrorResponse><Error>`) and a second SigV4
  middleware (S3 Control error documents, no presigned URLs). Like the s3 SDK, the s3control SDK signs the escaped
  path once (its endpoint rules disable double encoding), so it must not use `EscapedPathSigning`.
- **Not implemented** (501 `NotImplemented`): lifecycle, replication, website, logging, notifications, object
  lock, SSE-C/KMS, Select, browser POST uploads.

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/s3/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/s3/terraform/main.tf](../../examples/s3/terraform/main.tf), embedded by
`examples/s3/terraform/example.go`, so the tab always shows the tested example. **When OpenS3's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.

## LLM documentation (`llm.txt`)

[`apps/go/s3/server/llm.txt`](../../apps/go/s3/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.

## Anonymous access

`s3.anonymousAccess` (default on) plugs `anonymousAuthorizer` (`apps/go/s3/server/iam_authorizer.go`) into
`AuthOptions.Anonymous`. Unsigned requests reuse `resourceMapper` and `iamauth.Authorizer.CheckAnonymous`: only
`Principal: "*"` bucket policy grants allow them and the `anonymousDenied` admin actions never are. Missing keys
become 403 without a public `s3:ListBucket` (`handlers.WithHiddenMissingKeys`). Keep the tests in
`anonymous_access_test.go` in sync when changing the mapping.
