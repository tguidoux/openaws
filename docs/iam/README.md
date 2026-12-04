# OpenIAM

OpenIAM is a self-hosted, AWS-compatible **Identity and Access Management** service: users, groups,
roles, instance profiles, managed and inline policies, permissions boundaries, access keys, OpenID Connect identity providers and
**STS** (temporary credentials, `AssumeRole`, `AssumeRoleWithWebIdentity`). When it is enabled, **every openaws service** (SQS, SSM, CloudWatch,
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
  permissions boundaries, identity providers (OIDC) and a policy simulator. Sign in with a root access key or the key of a principal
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

### Where temporary credentials are accepted

Temporary credentials (`ASIA...` access key + secret + session token, from `AssumeRole`,
`AssumeRoleWithWebIdentity`, `GetSessionToken`, ...) work everywhere a user's access key does, with the
same rules: expiry, the role's policies, session policies and the role's account.

| Service | Route | How the session token is sent |
|---------|-------|-------------------------------|
| every service | AWS API (SigV4 middleware), incl. S3 presigned URLs | `X-Amz-Security-Token` header or query parameter |
| every service | web UI sign-in | *Session token* field of the sign-in form (the sign-in ends when the credentials expire) |
| cloudwatch | remote_write, OTLP/HTTP, Datadog, Prometheus query API | SigV4 (`monitoring` or `aps`) with `X-Amz-Security-Token`, or API key + `X-Amz-Security-Token` header |
| cloudwatch | OTLP/gRPC (4317) | SigV4 in the gRPC metadata, or API key + `x-amz-security-token` metadata |
| ecr | registry `/v2/` | `GetAuthorizationToken` token (carries the session token), or basic auth + `X-Amz-Security-Token` header (`ecr.registryBasicAuth`) |
| shared | `iamauth.Enforcement.CheckKey`, `iamauth.SigV4Verifier` | the session token argument / SigV4 headers |

Routes that never take access keys: the SSM agent API (`/agent/`, `/v1/data-channel/`, agent tokens),
the OpenFlags SDK data plane (SDK keys), StatsD (UDP, unauthenticated), the console (its own password),
and OpenS3 browser POST uploads (not implemented).

## IRSA for Kubernetes (k3s, kind, ...)

Pods get role credentials from their ServiceAccount token with `sts:AssumeRoleWithWebIdentity`, exactly like
IRSA on EKS: no access key anywhere, the SDKs refresh the credentials by themselves.

```mermaid
sequenceDiagram
    participant K as kube-apiserver
    participant P as Pod (AWS SDK)
    participant I as OpenIAM (STS)
    participant S as openaws service
    K-->>P: projected ServiceAccount token (aud=sts.amazonaws.com), mounted as a file
    P->>I: AssumeRoleWithWebIdentity (unsigned): RoleArn + WebIdentityToken
    I->>I: verify the JWT with the provider keys (kid, RS256/ES256, iss, aud, exp)
    I->>I: role trust policy: Principal.Federated = provider ARN, conditions on <issuer>:sub / :aud
    I-->>P: ASIA… credentials (up to the role MaxSessionDuration)
    P->>S: SigV4 with the session credentials
```

**1. Register the cluster's ServiceAccount issuer** (`kubectl get --raw /.well-known/openid-configuration`
prints it; k3s defaults to `https://kubernetes.default.svc.cluster.local`):

```bash
aws iam create-open-id-connect-provider --url https://kubernetes.default.svc.cluster.local \
  --client-id-list sts.amazonaws.com --thumbprint-list 0000000000000000000000000000000000000000
```

**2. Signing keys.** Like AWS, OpenIAM fetches `{issuer}/.well-known/openid-configuration` and its `jwks_uri`
(HTTPS only, cached 15 minutes, refetched at most once a minute when a token has an unknown `kid`, so key
rotation is automatic). A self-signed or private-CA issuer is trusted when a certificate of its chain has one of
the provider's SHA-1 `ThumbprintList` values (the host name is always verified). To make a cluster's issuer
fetchable, serve discovery anonymously and give the issuer a URL OpenIAM can reach:

```bash
kubectl create clusterrolebinding oidc-discovery-anonymous \
  --clusterrole=system:service-account-issuer-discovery --group=system:unauthenticated
# k3s: --kube-apiserver-arg=service-account-issuer=https://<api-host>:6443
#      --kube-apiserver-arg=service-account-jwks-uri=https://<api-host>:6443/openid/v1/jwks
```

When OpenIAM can't reach the issuer, upload the keys instead (openaws extension `PutOpenIDConnectProviderJWKS`,
the **Identity providers** page of the UI, or the CLI). Upload them again after a signing key rotation:

```bash
kubectl get --raw /openid/v1/jwks | openaws iam put-oidc-jwks --endpoint http://localhost:9380 \
  --provider-arn arn:aws:iam::123456789012:oidc-provider/kubernetes.default.svc.cluster.local --jwks-file -
```

**3. Create the role.** Always pin `:sub`: a trust policy naming only the provider lets every pod of the cluster
assume the role.

```bash
cat > trust.json <<'JSON'
{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
  "Principal":{"Federated":"arn:aws:iam::123456789012:oidc-provider/kubernetes.default.svc.cluster.local"},
  "Action":"sts:AssumeRoleWithWebIdentity",
  "Condition":{"StringEquals":{
    "kubernetes.default.svc.cluster.local:sub":"system:serviceaccount:arc-runners:ci-deployer",
    "kubernetes.default.svc.cluster.local:aud":"sts.amazonaws.com"}}}]}
JSON
aws iam create-role --role-name ci-deployer --assume-role-policy-document file://trust.json --max-session-duration 14400
```

Condition keys: `<issuer>:sub`, `<issuer>:aud`, `<issuer>:oaud`, `<issuer>:amr`, `aws:FederatedProvider`,
`sts:RoleSessionName`, and for Kubernetes tokens `<issuer>:kubernetes.io/namespace` and
`<issuer>:kubernetes.io/serviceaccount/name` (`<issuer>` is the URL without `https://`).

**4. Configure the pod** (no webhook needed when you own the pod spec):

```yaml
env:
  - {name: AWS_ROLE_ARN, value: arn:aws:iam::123456789012:role/ci-deployer}
  - {name: AWS_WEB_IDENTITY_TOKEN_FILE, value: /var/run/secrets/openaws/token}
  - {name: AWS_ENDPOINT_URL_STS, value: http://openaws-iam.openaws:9380}
  - {name: AWS_REGION, value: us-east-1}
volumeMounts:
  - {name: openaws-token, mountPath: /var/run/secrets/openaws, readOnly: true}
volumes:
  - name: openaws-token
    projected:
      sources:
        - serviceAccountToken: {audience: sts.amazonaws.com, expirationSeconds: 3600, path: token}
```

`AssumeRoleWithWebIdentity` is the only action served unsigned. It is limited to 60 calls per minute per provider
and subject, tokens are at most 16 KiB and 24 hours long, and only RS256/ES256 tokens with a `kid` are accepted.
Tokens are never logged.

## Terraform

Manage users, groups, roles and policies with the official `hashicorp/aws` provider (v5 or v6): point the `iam` and
`sts` endpoints at OpenIAM. Policies created here are enforced on every service that has `openaws.iam.url` set.

```hcl
provider "aws" {
  region                      = "us-east-1"
  access_key                  = "AKIA..."
  secret_key                  = "..."
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true

  endpoints {
    iam = "http://localhost:9380"
    sts = "http://localhost:9380"
  }
}

resource "aws_iam_user" "ci" {
  name = "ci"
}

resource "aws_iam_access_key" "ci" {
  user = aws_iam_user.ci.name
}

resource "aws_iam_user_policy_attachment" "ci" {
  user       = aws_iam_user.ci.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSQSFullAccess"
}
```

Supported: `aws_iam_user`, `aws_iam_group`, `aws_iam_group_membership`, `aws_iam_user_group_membership`,
`aws_iam_role`, `aws_iam_instance_profile`, `aws_iam_policy`, `aws_iam_user_policy`, `aws_iam_group_policy`,
`aws_iam_role_policy`, the `*_policy_attachment` resources, `aws_iam_access_key`,
`aws_iam_openid_connect_provider` and the `aws_iam_policy_document` data source. Without
`skip_requesting_account_id`, the provider looks up the account with `sts:GetCallerIdentity`, which OpenIAM serves.

Run it from [examples/iam/terraform](../../examples/iam/terraform/main.tf) against a local server (it uses the dev
key of `config.yaml`; pass your own with `-var access_key=... -var secret_key=...`):

```bash
cd examples/iam/terraform
terraform init && terraform apply
```

The web UI's **Terraform** tab shows this setup with the endpoint of the running server and the full example.
See [docs/terraform.md](../terraform.md) for a provider block covering every service.

## Deploy

| How | Command |
|-----|---------|
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set global.openaws.token.value=$(openssl rand -hex 32) --set iam.enabled=true --set iam.secret.serverSecret=$(openssl rand -hex 32) --set global.openaws.iamEnabled=true --set sqs.enabled=true ...` |
| Helm (single service) | `helm install sqs deploy/helm/sqs --set openaws.token.secretName=openaws-token --set openaws.iam.url=http://openaws-iam:9380` |
| Docker Compose | `OPENAWS_IAM_URL=http://iam:9380 bazel run //apps/docker_compose/openaws:stack.up` |

See [examples/iam](../../examples/iam/README.md) for more.
