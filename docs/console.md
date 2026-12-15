# Console, onboarding and credentials management

The services do not need any of this. Each openaws service runs on its own, with or without its own web UI.
On top of that, there are three optional layers that share **one token** (`openaws.token`, env `OPENAWS__TOKEN`):

| Layer | What it gives you | Needs a UI? |
|-------|-------------------|-------------|
| **Admin API** (on every service) | Manage access keys over HTTP at `/openaws/admin/v1/` | No |
| **`openaws` CLI** | `openaws credentials create/list/delete`, `openaws onboard`, `openaws iam put-oidc-jwks` | No |
| **Console** (`apps/go/console`) | One web UI for every registered service, an onboarding wizard, and access keys that work on every service | Yes (optional) |
| **OpenIAM enforcement** (`openaws.iam.url`) | Every service authenticates keys with [OpenIAM](iam/README.md) and authorizes requests against IAM policies | No |

Without a token, the admin API is off, services don't register, and nothing changes compared to a plain service.

```mermaid
flowchart LR
  subgraph services[openaws services]
    sqs[sqs-server<br/>API + UI + admin API]
    ssm[ssm-server<br/>API + UI + admin API]
    cw[cloudwatch-server<br/>API + UI + admin API]
    tickets[tickets-server<br/>API + UI + admin API]
    flags[flags-server<br/>API + UI + admin API]
  end
  console[openaws console<br/>:9320]
  cli[openaws CLI]
  user((browser))
  sqs -- heartbeat every 15s --> console
  ssm -- heartbeat every 15s --> console
  cw -- heartbeat every 15s --> console
  tickets -- heartbeat every 15s --> console
  flags -- heartbeat every 15s --> console
  user --> console
  console -- /services/sqs/* proxy --> sqs
  console -- /services/ssm/* proxy --> ssm
  console -- /services/cloudwatch/* proxy --> cw
  console -- /services/tickets/* proxy --> tickets
  console -- /services/flags/* proxy --> flags
  console -- admin API --> sqs & ssm & cw & tickets & flags
  cli -- admin API --> sqs & ssm & cw & tickets & flags
  cli -- onboarding API --> console
```

## Managing credentials without a UI

Every service has three ways to manage access keys. None of them needs the console:

1. **Config file:** `auth.initialCredentials`. The keys are imported at startup, and keys that already exist are skipped.
2. **Admin API:** set `openaws.token`. All requests need `Authorization: Bearer <token>`.

   ```bash
   curl -H "Authorization: Bearer $OPENAWS_TOKEN" http://localhost:9324/openaws/admin/v1/credentials
   curl -H "Authorization: Bearer $OPENAWS_TOKEN" -X POST -d '{"label":"ci"}' http://localhost:9324/openaws/admin/v1/credentials
   curl -H "Authorization: Bearer $OPENAWS_TOKEN" -X DELETE http://localhost:9324/openaws/admin/v1/credentials/<id>
   ```

   | Endpoint | Description |
   |----------|-------------|
   | `GET /openaws/admin/v1/info` | Service name, region, account, whether SigV4 auth is on |
   | `GET /openaws/admin/v1/credentials` | List keys (secrets are never returned) |
   | `POST /openaws/admin/v1/credentials` | `{"label"}` generates a key. Add `{"accessKeyId","secretAccessKey"}` to import an existing key (409 if it already exists). Optional `region` and `accountId` default to the service's own. The secret is returned only in this response. |
   | `DELETE /openaws/admin/v1/credentials/{id}` | Delete a key |
   | `GET /openaws/admin/v1/overview` | At-a-glance state for the console home: `stats` (counts), `attention` (what needs someone now, most urgent first, at most 5, `attentionTotal`), `recent` (latest recorded changes). 404 when the service publishes none |

   The admin API runs on the API port, in front of SigV4. It authenticates with the token only.
3. **`openaws` CLI**, built from `apps/go/cli` (`bazel run //apps/go/cli:openaws -- ...`):

   ```bash
   export OPENAWS_TOKEN=...
   openaws credentials create --endpoint http://localhost:9324 --label ci
   # One key for several services (generated once, then imported into each one):
   openaws credentials create --endpoint http://localhost:9324 --endpoint http://localhost:9330
   openaws credentials list   --endpoint http://localhost:9324
   openaws credentials delete --endpoint http://localhost:9324 <id>
   ```

Each service UI also has its own `/credentials` page. That UI is optional (`ui.enabled`).

## The console

The console is a separate, optional binary and image: `ghcr.io/tguidoux/openaws/console`, default port `9320`.

- **Only registered services are shown.** A service registers itself when `openaws.console.url` (`OPENAWS__CONSOLE__URL`)
  and the token are set. It then sends a heartbeat every 15s. A service that stops sending heartbeats disappears
  after `console.serviceTtlSeconds` (default 45s). A console restart needs no extra step: services register again on
  their next heartbeat, retrying quickly while the console is down.
- **The same UI for every service.** The console reverse-proxies each service's own UI under `/services/<name>/`.
  - Root-relative links, forms and redirects are rewritten to stay under that prefix.
  - The shared `app.js` reads the `<meta name="openaws-base-path">` tag the console adds, so its API calls work too.
  - The global console bar (`ui.RenderTopBar`) is injected at the top of every page and replaces the service's own
    bar: a Services menu grouped by category (Storage, Containers, Application integration, Management and
    governance, Developer tools, Security), search (`/` or Ctrl/Cmd+K) across every service and page, the default
    region, the theme switch and the account menu (Access keys, Settings, Sign out).
  - Cookies a service UI sets (e.g. the OpenTickets acting member) are scoped to `/services/<name>/` and forwarded
    back to that service only. The console session cookie never reaches services and services cannot overwrite it.
  - New services get this for free when their UI is built on `pkgs/v1/server/ui`.
- **Overview on the home page.** Above the service directory, the home page shows what needs attention across
  services (CloudWatch alarms in ALARM or with insufficient data, CodeDeploy deployments waiting for approval,
  SQS dead-letter queues holding messages, OpenFlags environments deploying or rolled back, SSM instances that lost
  their connection, urgent open OpenTickets issues), a few counts per service, and the latest recorded changes
  (alarm history, deployments, the OpenFlags audit log, Run Command, updated issues). Everything comes from each
  service's `GET /openaws/admin/v1/overview` (`console.Service.Overview`), read in parallel with a 2s timeout per
  service. A service without the admin API, without an overview (older version) or that does not answer is named
  under the overview with the reason, and shown nowhere else: the page never guesses.
- **Access keys across services.** The Access keys page lists every access key once, with the services that hold it (read through each service's admin API). Creating a key
  there generates one key pair and imports it into every service, so a single AWS profile works everywhere. The
  console never stores secrets.
- **CLI setup.** The CLI setup page (`/cli-setup`) generates an AWS CLI and SDK profile for the services connected
  right now: `aws configure set` commands, the `~/.aws/config` / `~/.aws/credentials` blocks (a `services =`
  section with an `endpoint_url` per AWS service ID) and the `AWS_ENDPOINT_URL_<SERVICE>` variables. OpenIAM fills
  both `iam` and `sts`, OpenFlags both `appconfig` and `appconfigdata`; services with no AWS SDK counterpart
  (OpenTickets) are listed apart. The form takes the profile name, region and access key ID; the secret is never
  sent to the console (the snippets keep a `<secret-access-key>` placeholder).
- **Service UI sign-in.** Every service UI requires a sign-in on its own port (see
  [server-components.md](server-components.md#ui-sign-in)). The proxy replaces the browser's `Authorization` header
  with `Bearer <openaws.token>`, so proxied UIs work without a second login. A service accepts its `openaws.token`
  and its `openaws.console.token`. If the console's token matches neither, the proxied page explains the mismatch
  (the service logs it too) and offers the access-key sign-in; fix it by setting the same token on both sides.
- **Login.** The console password chosen during onboarding protects the console and every proxied UI. It is stored
  as a PBKDF2-SHA256 hash. To turn login off, set `console.login: false`; only do this when network access to the
  console is restricted. Sessions are kept in memory, so run a single replica.
- **LLM documentation**: `GET /llm.txt` (alias `/llms.txt`, public) describes the console's machine API and links
  to the `/llm.txt` of every service ([`apps/go/console/server/llm.txt`](../apps/go/console/server/llm.txt)).
- **Machine endpoints**, authenticated with the token:
  - `POST /api/v1/register`: service heartbeats.
  - `GET /api/v1/services`: list registered services.
  - `POST /api/v1/onboarding`: the onboarding from the CLI.

Services that cannot reach the console, for example on another network, can be listed statically in
`console.services` (`name`, `title`, `apiUrl`, `uiUrl`, `adminApi`).

## Onboarding

The first visit to the console opens a one-time setup:

1. **Console password**, at least 12 characters. This step is skipped when login is disabled.
2. **First access key** (optional): one key created on every registered service. The secret is shown once.
3. **Customization** (optional): display name, plus the default region and account ID for new keys.

You can run the same setup without a browser:

```bash
openaws onboard --console http://localhost:9320 --password '<12+ chars>' --display-name "Acme Cloud"
```

Onboarding runs once. Its state (password hash and settings) is saved to `console.statePath`. In the chart it
lives on a PersistentVolumeClaim.

## Deploying

### Kubernetes (Helm umbrella chart)

```bash
helm dependency build deploy/helm/openaws
helm install openaws deploy/helm/openaws \
  --set global.openaws.token.value=$(openssl rand -hex 32) \
  --set console.enabled=true --set global.openaws.consoleEnabled=true \
  --set sqs.enabled=true --set sqs.secret.serverSecret=$(openssl rand -hex 32) \
  --set ssm.enabled=true --set ssm.secret.serverSecret=$(openssl rand -hex 32) \
  --set cloudwatch.enabled=true --set cloudwatch.secret.serverSecret=$(openssl rand -hex 32)
kubectl port-forward svc/openaws-console 9320
```

- The umbrella chart puts the token in an `openaws-token` Secret. The console and every service read it from there.
- Every enabled service registers with `http://openaws-console:9320` and reports its in-cluster API and UI URLs.
  The endpoint shown to users is `http://<nodeAddress>`.
- To add a service, enable it and it shows up in the console. Disable it and it disappears.
- Leave `console.enabled` off and you keep the admin API on every service (manage keys with the CLI and the token)
  but have no web console.
- To use an existing Secret instead of a token value, set `global.openaws.token.secretName`.

A standalone service chart supports the same wiring through its own values:
`openaws.token.secretName` and `openaws.console.url`.

### Local stack from source (Bazel)

```bash
bazel run //apps/docker_compose/openaws:stack.up     # build images from the working tree, load them, start
bazel run //apps/docker_compose/openaws:stack.down   # stop and remove containers (named volumes keep the data)
```

`apps/docker_compose/openaws` uses the same wiring as the compose example below, but with the locally built
images (`console:latest`, `sqs-server:latest`, `ssm-server:latest`, `cloudwatch-server:latest`). The token defaults to
`dev-only-openaws-token`; set `OPENAWS_TOKEN` to override it. The `docker_compose` rule is in
`tools/rules/docker_compose` (ported from tguidoux/source). It downloads a pinned docker-compose binary, and you
need a running Docker daemon.

### Docker Compose

[`examples/openaws/docker-compose.yml`](../examples/openaws/docker-compose.yml) runs the console, sqs, ssm and cloudwatch, wired
together with the same environment variables. Comment out a service and it disappears from the console. Only the API
ports and the console are published: the service UIs are reached through the console, and `UI__ALLOWEDHOSTS` rejects
any other `Host` name.

### Configuration reference (services)

```yaml
openaws:
  token: ""                 # OPENAWS__TOKEN: enables the admin API + console registration
  console:
    url: ""                 # OPENAWS__CONSOLE__URL: console to register with
    apiUrl: ""              # how the console reaches this API (default http://<nodeAddress>)
    uiUrl: ""               # how the console reaches this UI (default http://localhost:<ui.port>)
    publicUrl: ""           # endpoint shown to users (default http://<nodeAddress>)
  iam:
    url: ""                 # OPENAWS__IAM__URL: enforce OpenIAM (e.g. http://iam:9380)
    cacheSeconds: 30        # OPENAWS__IAM__CACHESECONDS: identity cache (negative = off)
```

With OpenIAM enforced, access keys live in OpenIAM. Keys the console creates during onboarding are
synced into every registered service, including iam-server, where they become the account's root
access keys, so the onboarding key keeps working everywhere. Create users, roles and policies in the
OpenIAM UI or with `aws iam`.

A service with `openaws.iam.url` registers with `iamManaged: true`. Its own credential store is no longer
used for authentication, so its UI says so: the sign-in page asks for an OpenIAM key, and the Credentials
page explains that OpenIAM manages the keys, shows the service's unused keys and offers no create form
(`POST /credentials` is refused). Through the console, `/services/<svc>/credentials` redirects to
`/services/iam/credentials?from=<svc>`. The service tile shows "Keys managed by OpenIAM".

## Adding the console to a new service

Services generated with `bazel run //tools/scaffold -- new <name>` are wired automatically
(`console.Setup` in `main.go`, `openaws:` in `config.go` and the chart). For a hand-written service, call
`console.Setup` from `pkgs/v1/server/console` on the API handler (see `apps/go/sqs/server/main.go`).
