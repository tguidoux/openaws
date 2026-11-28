# OpenTickets Examples

Ready-to-use examples for running OpenTickets in various environments.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/tickets/server:tickets-server` |
| Docker | `docker run -p 9340:9340 ghcr.io/tguidoux/openaws/tickets-server:latest` |
| Helm | `helm install tickets deploy/helm/tickets --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set tickets.enabled=true --set tickets.secret.serverSecret=...` |

## AWS CLI

```bash
export AWS_DEFAULT_REGION=us-east-1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
aws --endpoint-url http://localhost:9340 --no-sign-request tickets <action>
```

The scaffold returns a valid AWS `UnknownOperationException` error for every action until real
actions are implemented; see [docs/tickets/README.md](../../docs/tickets/README.md).
