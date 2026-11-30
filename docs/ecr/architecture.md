# OpenECR Architecture

```mermaid
flowchart LR
    subgraph clients
        AWSCLI["aws ecr / AWS SDKs"]
        DOCKER["docker login / push / pull"]
    end
    subgraph server["ecr-server (apps/go/ecr/server)"]
        MW["RequestLogger → SigV4 Auth → Rate limiter → console.Setup"]
        API["handlers: AWS JSON 1.1 actions"]
        REG["handlers: OCI Distribution /v2/"]
        UI["Web UI"]
    end
    subgraph engine["pkgs/v1/ecr"]
        E["Engine"]
        PT["pull-through upstream client"]
        GC["blob GC + lifecycle evaluator"]
    end
    KV[("kv.Store\nmemory | sqlite | badger | postgres")]
    BLOB[("blob.Store\nmemory | filesystem | s3")]
    UP[("upstream registry\nDocker Hub, GHCR, ...")]

    AWSCLI --> MW --> API --> E
    DOCKER --> MW --> REG --> E
    UI --> E
    E --> KV
    E --> BLOB
    PT --> UP
    GC --> BLOB
```

## Split of concerns

- **`pkgs/v1/ecr`** — the domain engine: repositories, images, tags, manifests, uploads,
  policies, lifecycle, pull-through rules, registry settings, authorization tokens, GC. No HTTP
  or wire-format code. Metadata lives in the shared `kv.Store`; blobs in a `blob.Store`.
- **`pkgs/v1/ecr/blob`** — the pluggable blob store (memory, filesystem, S3-compatible) with a
  conformance suite. Content-addressed by digest, shared across repositories, no refcounting:
  reachability is computed from the manifests and unreferenced blobs are swept by the GC.
- **`apps/go/ecr/server/handlers`** — the wire layer: AWS JSON 1.1 dispatch (`X-Amz-Target`), the
  OCI Distribution endpoint (`/v2/`), the registry token flow, error rendering.
- **`apps/go/ecr/server/ui`** — the web dashboard on the shared UI base.

## The registry endpoint

Like real ECR, the Docker registry endpoint runs on the API port
(`<account>.dkr.ecr.<region>.amazonaws.com` is the same service as the ECR API). `/v2/` is
exempt from SigV4 and authenticated by the ECR authorization token instead: an HMAC-signed,
12h-expiring value bound to the access key, issued by `GetAuthorizationToken` and used as the
`docker login` password (HTTP Basic `AWS:<token>`). No secret is stored: the signature is
verified with `ecr.serverSecret`.

Uploads stream straight to the blob store (chunked parts land in the OS temp dir and are
assembled on completion; nothing is buffered in memory) and the digest is verified on
completion.

## Pull-through cache

A pull of `<prefix>/<upstream-repo>:<tag>` where `<prefix>` matches a pull-through rule lazily
creates the ECR repository, fetches the manifest from the upstream registry (any OCI registry:
Docker Hub, GHCR, Quay, ECR Public, ...), downloads the missing blobs and stores the manifest.
The upstream client is `pkgs/v1/ecr/pullthrough.go` (`HTTPUpstream`); credentials come from the
`ecr.pullThrough.upstreams` config.

## Background work

- **Blob GC** (`ecr.gc`): mark from every stored manifest (config, layers, child manifests),
  sweep the blobs that are not reachable. Runs every `intervalSeconds`; upload sessions idle for
  longer than `gracePeriodSeconds` are expired.
- **Lifecycle evaluator** (`ecr.lifecycleIntervalSeconds`): applies every repository's lifecycle
  policy (expire images past the count/age rules).

## IAM

`iam_authorizer.go` describes each ECR action for OpenIAM: `ecr:<Action>` on the repository
ARN, the repository policy as the resource-based policy, repository tags as
`aws:ResourceTag/<key>`. Registry-level actions are on `*`. The `/v2/` endpoint is authorized
per-request with the token's access key.
