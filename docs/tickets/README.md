# OpenTickets

OpenTickets is a self-hosted, AWS-API-compatible server for Linear-style issue tracking (workspaces, teams, issues, projects, cycles) with an AWS-style API. It was generated with the
openaws service scaffold; this page documents what was generated and what to build next.

| Document | Description |
|----------|-------------|
| [Configuration](configuration.md) | Server configuration file format and options |
| [Adding a service](../../docs/adding-a-service.md) | How the scaffold works and what to implement next |

## Quick Start

```bash
bazel run //apps/go/tickets/server:tickets-server
```

- API: `http://localhost:9340` (AWS JSON 1.1, `X-Amz-Target: OpenTickets.<Action>`)
- Web UI: `http://localhost:9341` (placeholder page)
- Metrics: `http://localhost:9342/metrics`
- Health: `http://localhost:8001/health` (non-local environments)

The scaffold implements a single example action flow: every request is dispatched through the
`apps/go/tickets/server/handlers` package and unknown actions return a valid AWS
`UnknownOperationException` error response. Implement real actions by registering them in the
`actions` map in [handlers.go](../../apps/go/tickets/server/handlers/handlers.go).

## Deploy

| How | Command |
|-----|---------|
| Helm | `helm install tickets deploy/helm/tickets --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set tickets.enabled=true --set tickets.secret.serverSecret=...` |

See [examples/tickets](../../examples/tickets/README.md) for more.
