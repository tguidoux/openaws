# OpenTickets

OpenTickets is a self-hosted, Linear-style issue tracker with an **AWS-style API**. It provides
workspaces, teams (with `ENG-123` issue keys), configurable workflow states, issues with sub-issues,
priorities, estimates, labels, due dates, relations, comments and activity history, plus projects
(with milestones), cycles (sprints), members with roles, webhooks and resource tags.

There is no AWS service for issue tracking, so OpenTickets follows the conventions of AWS APIs:
any AWS SDK, SigV4 signer or tool that speaks AWS JSON 1.1 can call it.

| Convention | OpenTickets |
|------------|-------------|
| Wire protocol | AWS JSON 1.1: `POST /`, `X-Amz-Target: OpenTickets.<Action>`, `Content-Type: application/x-amz-json-1.1` |
| Authentication | AWS Signature Version 4, signing name `tickets` |
| Errors | `{"__type": "ResourceNotFoundException", "message": "..."}` with `X-Amzn-ErrorType` and a matching HTTP status |
| Members | PascalCase (`IssueId`, `NextToken`, `MaxResults`, ...) |
| Resource names | ARNs: `arn:aws:tickets:<region>:<account>:issue/<id>` (also `workspace`, `team`, `project`, `cycle`, `webhook`, `member`, `label`) |
| Pagination | `MaxResults` (1-250, default 50) + opaque `NextToken` |
| Idempotency | `ClientToken` on `Create*` actions (same token + same input = same resource) |
| Timestamps | Epoch seconds with millisecond fractions |
| Tags | `TagResource` / `UntagResource` / `ListTagsForResource` by ARN (50 tags, `aws:` prefix reserved) |
| Batch actions | `BatchUpdateIssues` returns `Successful` and `Failed` entries, like AWS batch APIs |
| Events | Webhooks with Amazon EventBridge-shaped payloads (`source: openaws.tickets`), signed with HMAC-SHA256 |

| Document | Description |
|----------|-------------|
| [API reference](api-reference.md) | Every action, its input and output, and error codes |
| [Architecture](architecture.md) | Domain model, storage layout, permissions, web UI |
| [Events](events.md) | Webhooks: payload format, signatures, retries |
| [Configuration](configuration.md) | Server configuration file format and options |
| [AGENTS.md](AGENTS.md) | Guide for contributors and AI agents |

## Quick start

```bash
bazel run //apps/go/tickets/server:tickets-server
```

- API: `http://localhost:9350`
- Web UI: `http://localhost:9351` (the local config seeds an `Acme` workspace with an `ENG` team)
- Metrics: `http://localhost:9352/metrics`
- Health: `http://localhost:8001/health` (non-local environments)

Call the API with any SigV4 client. With curl (7.75+):

```bash
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production AWS_DEFAULT_REGION=us-east-1
ot() {
  curl -s http://localhost:9350/ --aws-sigv4 "aws:amz:$AWS_DEFAULT_REGION:tickets" \
    --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" \
    -H 'Content-Type: application/x-amz-json-1.1' -H "X-Amz-Target: OpenTickets.$1" -d "${2:-{\}}"
}
ot ListWorkspaces
ot GetWorkspace '{"WorkspaceId":"acme"}'
ot CreateIssue '{"TeamId":"<team id>","Title":"Login fails","Priority":"URGENT"}'
ot ListIssues '{"WorkspaceId":"<workspace id>","Filter":{"StateTypes":["UNSTARTED","STARTED"]},"SortBy":"PRIORITY"}'
```

With the AWS SDK for Go v2, use a generic Smithy client or sign plain HTTP requests with
`github.com/aws/aws-sdk-go-v2/aws/signer/v4` (service `tickets`). More examples are in
[examples/tickets](../../examples/tickets/README.md).

## Web UI

The web UI is a Linear-style app: a sidebar with workspaces, "My issues", teams, projects and settings;
issue lists grouped by status, priority, assignee or project; a kanban board with drag and drop;
an issue page with inline editing, a properties panel, sub-issues, relations and a comments and
activity timeline; project and cycle pages with progress; and settings for members, teams, workflow
states, labels and webhooks (with delivery history). Press `C` to create an issue and `/` to search.

The UI acts as the member selected at the bottom of the sidebar, so changes and comments are
attributed to them. Like every openaws UI, it has no login of its own: protect it at the network
level or through the openaws console.

The **Terraform** tab explains that OpenTickets has no AWS counterpart, so the `hashicorp/aws` provider has no
resources for it (see [docs/terraform.md](../terraform.md)).

### openaws console

With `openaws.token` and `openaws.console.url` set (`OPENAWS__TOKEN`, `OPENAWS__CONSOLE__URL`; set by the
umbrella Helm chart and the local compose stack), tickets-server registers with the console. The console then
shows **OpenTickets** in its navigation, proxies the whole UI under `/services/tickets/`, and manages
OpenTickets access keys through the admin API (onboarding creates the first key on every service).
Set `openaws.console.uiUrl` when the console reaches the UI at another address than `localhost:<ui.port>`.

## Deploy

| How | Command |
|-----|---------|
| Docker | `docker run -p 9350:9350 -p 9351:9351 -e TICKETS__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/tickets-server:latest` |
| Helm | `helm install tickets deploy/helm/tickets --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set tickets.enabled=true --set tickets.secret.serverSecret=...` |
| Local stack | `bazel run //apps/docker_compose/openaws:stack.up` (console + sqs + ssm + tickets) |

See [examples/tickets](../../examples/tickets/README.md) for more.
