# Concepts

OpenFlags follows the AWS AppConfig resource model, so everything you know about AppConfig applies.

```mermaid
flowchart LR
    App[Application] --> Env[Environments<br/>dev, prod]
    App --> Profile[Configuration profile<br/>AWS.AppConfig.FeatureFlags]
    Profile --> V1[Version 1] & V2[Version 2] & V3[Version 3]
    V2 -- deployment #4<br/>strategy --> Env
    Env -- AppConfigData / SDK --> Clients
```

| Resource | Description |
|----------|-------------|
| **Application** | A namespace (a service, an app). |
| **Environment** | A deployment target of the application (`dev`, `staging`, `prod`). |
| **Configuration profile** | A configuration. `AWS.AppConfig.FeatureFlags` profiles hold flags; `AWS.Freeform` profiles hold any JSON/YAML/text. Only hosted profiles (`LocationUri: hosted`) are supported. |
| **Hosted configuration version** | An immutable, numbered snapshot of the profile's content. Every edit (API, UI toggle, rule change) creates a new version. |
| **Deployment** | Rolls one version out to one environment with a **deployment strategy**. One deployment per environment at a time. |
| **Deployment strategy** | How fast clients get the new version: growth type (linear/exponential), growth factor, duration, final bake time. |

## Editing and deploying

Edits never affect clients directly: they create a version, and a deployment makes it live.

- **One-click toggle** (UI or `POST /openflags/v1/.../flags/{flag}/toggle` with `deploy: true`):
  changes the flag in one environment and deploys the new version to that environment immediately with
  the `OpenFlags.Instant` strategy.
- **Draft changes** (rules, settings, default toggle): saved as a new version; deploy it from the profile
  page to the environments you choose, with any strategy.

Because every environment shares one document, per-environment values live in the flag's
`_openflags.defaults` block (see [targeting.md](targeting.md)). Deploying a version to `prod` also carries
any undeployed edits made for other environments; the profile page shows which environments are behind.

## Gradual deployments

A deployment's `PercentageComplete` grows with its strategy:

- `LINEAR`, growth factor *g*: *g*%, 2*g*%, ... spread evenly over the duration.
- `EXPONENTIAL`, growth factor *g*: *g*%, 2*g*%, 4*g*%, ...
- After 100%, the deployment bakes for `FinalBakeTimeInMinutes`, then completes.

During a deployment, AppConfigData sessions are split between the previous and the new version by a
stable hash of the session's client ID, so each client consistently sees one version. Stop a deployment
(`StopDeployment`, UI **Roll back**) to return everyone to the previous version; revert a completed
deployment with `AllowRevert`. The server advances deployments every `flags.deploymentTickSeconds`.

Predefined strategies: `AppConfig.AllAtOnce`, `AppConfig.Linear50PercentEvery30Seconds`,
`AppConfig.Linear20PercentEvery6Minutes`, `AppConfig.Canary10Percent20Minutes`, and `OpenFlags.Instant`
(100% immediately, no bake).

## How flags are served

| Client | What it receives |
|--------|------------------|
| AppConfig clients (AWS SDK `appconfigdata`, AppConfig agent, `GetConfiguration`) | The flag **values** for the environment: `{"flag": {"enabled": true, ...attributes}}`, like AWS. Disabled flags are reduced to `{"enabled": false}`. Targeting rules are not applied (AppConfig has no user context). |
| Server-side evaluation (`POST /openflags/v1/evaluate`, `POST /openflags/v1/sdk/{key}/evaluate`) | The values evaluated for the given user attributes, with the matching rule and experiment assignment. |
| Local evaluation (Go SDK, GrowthBook SDKs) | The compiled flag definitions (`/openflags/v1/sdk/{key}`); the SDK evaluates rules locally with no network call per flag. |

## Audit log

Every mutating call (API or UI) is recorded with its actor (the SigV4 access key ID, `ui`, or `startup`),
the resource, and a summary; version creations list the flags they add, remove or modify. Browse it in the
UI (**Audit log**) or with `GET /openflags/v1/audit`. `flags.auditRetention` caps the number of events kept.
