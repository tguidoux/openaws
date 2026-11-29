# OpenTickets architecture

```mermaid
flowchart LR
    SDK[AWS SDK / CLI / curl --aws-sigv4] -->|AWS JSON 1.1 + SigV4| API
    Browser -->|HTML forms + fetch| UI
    subgraph tickets-server
        API[API :9350<br>RequestLogger → SigV4 Auth → RateLimit → handlers] --> Engine
        UI[Web UI :9351<br>pkgs/v1/server/ui] --> Engine
        Engine[pkgs/v1/tickets Engine] --> KV[(kv.Store<br>memory · sqlite · badger · postgres)]
        Engine -->|outbox, same transaction| KV
        Dispatcher[dispatcher] -->|due deliveries| KV
    end
    Dispatcher -->|HMAC-signed POST| Webhook[Webhook endpoints]
```

## Packages

| Package | Role |
|---------|------|
| `pkgs/v1/tickets/types` | AWS error type and codes, ARNs, timestamps, pagination, caller context, tags |
| `pkgs/v1/tickets` | The engine: one file per aggregate (`workspaces.go`, `members.go`, `teams.go`, `states.go`, `labels.go`, `issues.go`, `relations.go`, `comments.go`, `projects.go`, `cycles.go`, `webhooks.go`, `tags.go`), `store.go` (buckets, indexes, unique constraints), `events.go` (outbox), `validate.go` |
| `pkgs/v1/tickets/dispatcher` | Webhook delivery loop: HMAC signing, retries, SSRF protection |
| `apps/go/tickets/server/handlers` | AWS JSON 1.1 dispatch: `register(h, "CreateIssue", engine.CreateIssue)` maps each action to the engine method with the same name |
| `apps/go/tickets/server/ui` | Linear-style web app (server-rendered templates + small JS) |
| `apps/go/tickets/server` | `main.go`, config, storage, SigV4 auth wiring, startup workspaces |

The engine input and output structs are the wire shapes: handlers decode the body into
`<Action>Input` and encode the returned output, so there is a single definition of each member.

## Storage

Everything is stored as JSON in the shared transactional `kv.Store` (`pkgs/v1/common/kv`), so every
backend supported by openaws works. Credentials live in the same database.

| Bucket | Key | Value |
|--------|-----|-------|
| `tickets_workspaces`, `tickets_members`, `tickets_teams`, `tickets_states`, `tickets_labels`, `tickets_issues`, `tickets_relations`, `tickets_comments`, `tickets_projects`, `tickets_milestones`, `tickets_cycles`, `tickets_webhooks` | resource ID | resource JSON |
| `tickets_idx` | `<index>/<scope>/<id>` | id — secondary indexes (`team_issues/<teamId>/…`, `assignee_issues/<memberId>/…`, `label_issues`, `cycle_issues`, `child_issues`, …) |
| `tickets_uniq` | `<constraint>\0<scope>\0<value>` | id — unique keys (team key, issue identifier, member email, access key, label and state names, URL key) |
| `tickets_activity` | `<issueId>/<sequence>` | issue event |
| `tickets_deliveries` | `<webhookId>/<time>-<deliveryId>` | delivery with payload |
| `tickets_outbox` | delivery ID | delivery key (pending deliveries) |
| `tickets_tags` | ARN | tag map |
| `tickets_client_tokens` | `<action>\0<token>` | input fingerprint + resource ID |
| `tickets_counters` | name | sequence |

Every action runs in one kv transaction, including the activity entries and outbox records it writes,
so a change, its history and its events are committed (or rolled back) together. Issue numbers come
from the team counter inside the same transaction, which keeps identifiers unique and gapless.

`ListIssues` picks the most selective index for the filter (parent, cycle, milestone, project, teams,
assignees, else the workspace), then applies the remaining filters and sorts in memory.

## Identity and permissions

The SigV4 middleware attaches the verified access key to the request context
(`types.WithCaller`). The engine resolves it to the member whose `Principal` is that key in the
resource's workspace and applies the role (see the [API reference](api-reference.md#permissions)).
The web UI sets `Caller.MemberID` from the member picked in the sidebar.

## Events

See [events.md](events.md). The engine writes deliveries to the outbox; `Engine.SetOnEvent` wakes
the dispatcher after the transaction commits, and the dispatcher also polls so deliveries survive
restarts and retries are scheduled.

## Web UI

The UI is server-rendered on the shared openaws UI base (layout, theme, CSRF protection, credentials
and metrics pages), with its own stylesheet (`ui/assets/tickets.css`) and progressive-enhancement
script (`ui/assets/tickets.js`: dialogs, keyboard shortcuts, auto-saving pickers, board drag and drop).
All links are root-relative and the script builds URLs with `uiPath()`, so the UI also works
proxied by the openaws console.

| Route | Page |
|-------|------|
| `/` | Workspaces |
| `/w/<urlKey>/issues?team=&view=list\|board&group=state\|priority\|assignee\|project&…` | Issue list / board with filters |
| `/w/<urlKey>/issue/<ENG-1>` | Issue detail |
| `/w/<urlKey>/projects`, `/w/<urlKey>/project/<id>` | Projects |
| `/w/<urlKey>/team/<KEY>/cycles`, `/w/<urlKey>/cycle/<id>` | Cycles |
| `/w/<urlKey>/settings`, `/w/<urlKey>/team/<KEY>/settings`, `/w/<urlKey>/webhook/<id>` | Settings |
