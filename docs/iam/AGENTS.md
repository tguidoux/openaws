# iam service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenIAM. This service was generated
with `bazel run //tools/scaffold`; read [docs/adding-a-service.md](../adding-a-service.md) for
the conventions every openaws service follows.

## Golden Rules

1. **Search before writing.** Look at how the other services (tickets and flags are the newest reference) solve
   the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the
   AWS IAM and STS API references (Query protocol, XML responses, URL-encoded policy documents).
6. **Keep the service pattern.** Do not remove or rename shared config sections (`requestLogging`, `rateLimit`,
   `auth`, `openaws`, storage backends), chart files (`NOTES.txt`) or examples: `bazel run //tools/services:check`
   enforces them (see "The service pattern" in the root [AGENTS.md](../../AGENTS.md)).

## Project Layout

```
apps/go/iam/server/            # iam-server binary
├── main.go                    # config → storage → credentials → engine → startup seeding → middleware → console.Setup
│                              #   + the internal API (iamauth.NewHandler) for the other services
├── config.go / config.yaml    # ServerConfig (+ startup: policies, groups, users, roles)
├── auth_middleware.go         # Shared SigV4 middleware: services iam + sts, IAM: iamauth.Local{engine}
├── storage.go                 # Shared kv + credential stores; the credential store holds the ROOT access keys
├── startup_iam.go             # Idempotent seeding of the startup section
├── handlers/                  # Query protocol (Action=...), XML results/errors
│   ├── handlers.go            # Dispatch, iam:<Action> authorization, XML writer
│   ├── shapes.go              # XML result shapes
│   ├── actions_iam.go         # Users, groups, roles, access keys, tags, boundaries
│   ├── actions_instance_profiles.go # Instance profiles (Terraform aws_iam_role delete path)
│   ├── actions_policies.go    # Managed/inline policies, versions, attachments, simulators
│   └── actions_sts.go         # GetCallerIdentity, AssumeRole, GetSessionToken, GetFederationToken
└── ui/                        # Users, groups, roles, policies, simulator, root access keys, metrics
pkgs/v1/iam/                   # Domain engine on kv.Store (no HTTP)
├── engine.go                  # Engine, Options, Error (AWS codes), validation, pagination
├── entities.go                # Users, groups, roles, tags, permission boundaries
├── instance_profiles.go       # Instance profiles (one role each; DeleteRole conflicts while a role is in one)
├── policies.go                # Managed policies (+ built-in AWS managed policies), versions, inline policies
├── accesskeys.go              # Access keys (max 2 per user), last used
├── identity.go                # Resolve keys/sessions → iampolicy.Identity, SigningKey, Authorize
├── sts.go                     # Sessions (hashed tokens), AssumeRole (trust policy, tags, source identity)
├── oidc.go                    # OIDC providers, JWKS validation, discovery fetch (thumbprint-pinned TLS, cache)
├── jwt.go                     # Strict RS256/ES256 JWT verification (no third-party JWT library)
├── web_identity.go            # AssumeRoleWithWebIdentity (Federated trust, condition keys, rate limit)
├── oidctest/                  # Test helpers: sign tokens, build JWKS
└── simulate.go                # SimulatePrincipalPolicy / SimulateCustomPolicy, GetAccountSummary
pkgs/v1/common/iampolicy/      # Policy language + evaluator shared by every service (no service imports)
pkgs/v1/server/iamauth/        # Service ↔ OpenIAM: internal API handler, caching client, Authorizer, Mapper helpers
apps/go/<svc>/server/iam_authorizer.go  # Per-service Mapper: request → <svc>:<Action> + resource ARNs/policy/tags
```

## How cross-service enforcement fits together

1. `pkgs/v1/server/middleware.Auth` verifies SigV4. With `AuthOptions.IAM` set (a `KeyResolver`), it asks
   for the derived signing key + identity instead of reading a local credential store, stores the
   identity in the context (`iampolicy.WithIdentity`) and calls `AuthOptions.Authorize` with the body.
2. Services build these options with `iamauth.Setup(...)` + `enforcement.Apply(&opts)`. `Setup` returns nil
   (no-op) when `openaws.iam.url` is empty, so services work unchanged without OpenIAM.
3. `iamauth.Authorizer` calls the service `Mapper` (`iam_authorizer.go`) and evaluates the identity's
   policies with `iampolicy.Evaluate` for each resource.

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/iam/server:iam-server` |
| Run tests | `bazel test //apps/go/iam/... //pkgs/v1/iam/... //pkgs/v1/common/iampolicy/... //pkgs/v1/server/iamauth/...` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service iam` |

| Task | Where |
|------|-------|
| Add an IAM/STS action | engine method in `pkgs/v1/iam`, `h.register` entry + XML shape in `handlers/`, test in `handlers/tests`, row in `api-reference.md` |
| Add a condition operator / policy feature | `pkgs/v1/common/iampolicy` (+ tests); every service picks it up |
| Add an AWS managed policy | `awsManagedPolicies` in `pkgs/v1/iam/policies.go` |
| New service action or resource type | that service's `iam_authorizer.go` (+ its test), and the actions/ARNs table in `api-reference.md` |
| New service | the scaffold generates `iam_authorizer.go`; `tools/services:check` requires it and `iamauth.Setup` |

## Security notes

- `AssumeRoleWithWebIdentity` is the only unsigned action (`AuthOptions.AnonymousActions`); requests that carry an
  `Authorization` header or a security token are still verified. Token verification is security-critical: keep
  the algorithm allow-list (RS256/ES256), the mandatory `kid`, `iss`, `aud`, `exp` and size checks, and cover every
  change with a case in `pkgs/v1/iam/tests/web_identity_test.go`. Never log the token.

- Secret access keys and session secrets never leave OpenIAM: services receive SigV4 signing keys
  derived for one date/region/service.
- Session tokens are stored as SHA-256 hashes; the internal API compares the openaws token in constant time.
- Unknown keys or bad signatures are rejected. When OpenIAM is unreachable, services fail closed
  (`ServiceUnavailable`) and never fall back to allowing the request.

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/iam/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/iam/terraform/main.tf](../../examples/iam/terraform/main.tf), embedded by
`examples/iam/terraform/example.go`, so the tab always shows the tested example. **When OpenIAM's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.

## LLM documentation (`llm.txt`)

[`apps/go/iam/server/llm.txt`](../../apps/go/iam/server/llm.txt) is the plain-text API guide for LLMs and agents,
embedded in the binary and served without sign-in at `/llm.txt` (alias `/llms.txt`) on the API and UI ports.
**Update it in the same change whenever the API changes** (new or removed actions, parameters, endpoints, auth or
protocol details): `bazel run //tools/services:check` fails when an action of
[api-reference.md](api-reference.md) is not named in it.
