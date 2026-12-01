# OpenIAM

OpenIAM is a self-hosted, AWS-compatible **Identity and Access Management** service: users, groups,
roles, managed and inline policies, permissions boundaries, access keys and **STS** (temporary
credentials, `AssumeRole`). When it is enabled, **every openaws service** (SQS, SSM, CloudWatch,
OpenTickets, OpenFlags) authenticates access keys with OpenIAM and authorizes each request against
the caller's IAM policies and the resource's own policy. This gives you one IAM system for every
resource in the stack.

| Document | Description |
|----------|-------------|
| [API reference](api-reference.md) | IAM and STS actions, policy language, actions and ARNs of every service |
| [Configuration](configuration.md) | iam-server configuration and enabling OpenIAM on the other services |
| [AGENTS.md](AGENTS.md) | Code layout and common tasks |

## Quick start

```bash
export OPENAWS__TOKEN=$(openssl rand -hex 32)
bazel run //apps/go/iam/server:iam-server                    # API :9380, UI :9381

# Enforce OpenIAM on a service: same token + the OpenIAM URL.
OPENAWS__IAM__URL=http://localhost:9380 bazel run //apps/go/sqs/server:sqs-server
```

```bash
export AWS_ENDPOINT_URL_IAM=http://localhost:9380 AWS_ENDPOINT_URL_STS=http://localhost:9380
export AWS_ENDPOINT_URL_SQS=http://localhost:9324 AWS_REGION=us-east-1
# Root access key (seeded in config.yaml, or created in the UI / console / `openaws` CLI)
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production

aws sts get-caller-identity                                   # arn:aws:iam::123456789012:root
aws iam create-user --user-name dev
aws iam create-access-key --user-name dev                     # use these keys as "dev"
aws iam put-user-policy --user-name dev --policy-name orders --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:SendMessage",
    "Resource":"arn:aws:sqs:us-east-1:123456789012:orders"}]}'
# As dev: send to "orders" works, every other SQS action returns AccessDenied.
```

- API: `http://localhost:9380`, the AWS **Query** protocol for both IAM (`Version=2010-05-08`) and STS
  (`Version=2011-06-15`). Works with the AWS CLI and SDKs (`AWS_ENDPOINT_URL_IAM` / `_STS`).
- Web UI: `http://localhost:9381`, with users, groups, roles, policies (JSON editor), access keys,
  permissions boundaries and a policy simulator. Sign in with a root access key or the key of a principal
  allowed `iam:*` (`AdministratorAccess`, `IAMFullAccess`); only root can open *Root access keys*. Through the
  console, the shared `openaws.token` signs in.
- Metrics: `http://localhost:9382/metrics`; health: `http://localhost:8001/health` outside LOCAL.

## How enforcement works

```mermaid
sequenceDiagram
    participant C as Client (AWS SDK)
    participant S as openaws service (e.g. sqs-server)
    participant I as OpenIAM
    C->>S: SigV4-signed request (access key, optional session token)
    S->>I: POST /openaws/iam/v1/signing-key (bearer openaws token)
    I-->>S: derived SigV4 signing key + caller identity (policies, boundary, session policies, tags)
    S->>S: verify signature (the secret never leaves OpenIAM)
    S->>S: map request to <svc>:<Action> + resource ARNs (+ resource policy, tags)
    S->>S: evaluate IAM policies (explicit deny, boundary, session, resource policy)
    S-->>C: response or AccessDenied
```

- **Shared secret only for the internal API.** Services call OpenIAM with the shared openaws token
  (`OPENAWS__TOKEN`). OpenIAM returns the SigV4 signing key for the request's date, region and service,
  never the secret access key.
- **Local evaluation.** Each service evaluates policies itself, using the shared evaluator in
  `pkgs/v1/common/iampolicy`. Resource-based policies such as SQS queue policies and resource tags
  (`aws:ResourceTag/<key>`) come from the service's own data.
- **Caching.** Lookups are cached for `openaws.iam.cacheSeconds` (default 30). Policy changes and
  deleted keys take effect within that delay. Session credentials never outlive their expiration.
- **Fail closed.** If OpenIAM is unreachable, requests fail with `ServiceUnavailable`.
- **Root.** Root access keys are the access keys of the iam-server credential store: seeded in
  `auth.initialCredentials`, created on the UI's *Root access keys* page (root sign-in only), or created by the console
  onboarding and the admin API (`openaws` CLI). Root is allowed everything in its account. With
  OpenIAM enabled, a service's *own* credential store is no longer used for authentication, so
  create keys in OpenIAM.

## Deploy

| How | Command |
|-----|---------|
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set global.openaws.token.value=$(openssl rand -hex 32) --set iam.enabled=true --set iam.secret.serverSecret=$(openssl rand -hex 32) --set global.openaws.iamEnabled=true --set sqs.enabled=true ...` |
| Helm (single service) | `helm install sqs deploy/helm/sqs --set openaws.token.secretName=openaws-token --set openaws.iam.url=http://openaws-iam:9380` |
| Docker Compose | `OPENAWS_IAM_URL=http://iam:9380 bazel run //apps/docker_compose/openaws:stack.up` |

See [examples/iam](../../examples/iam/README.md) for more.
