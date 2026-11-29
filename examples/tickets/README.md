# OpenTickets Examples

Ready-to-use examples for running and calling OpenTickets.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/tickets/server:tickets-server` |
| Docker | `docker run -p 9350:9350 -p 9351:9351 -e TICKETS__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/tickets-server:latest` |
| Docker Compose | `docker compose -f examples/tickets/docker-compose/docker-compose.yml up` |
| Local openaws stack | `bazel run //apps/docker_compose/openaws:stack.up` |
| Kubernetes (raw manifests) | `kubectl apply -f examples/tickets/kubernetes/k8s.yaml` |
| Helm | `helm install tickets deploy/helm/tickets --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set tickets.enabled=true --set tickets.secret.serverSecret=...` |

## Calling the API

OpenTickets speaks AWS JSON 1.1 signed with SigV4 (signing name `tickets`). The
[commands/quick-start.sh](commands/quick-start.sh) script walks through a full workflow with
`curl --aws-sigv4`: workspace, member, team, labels, project, cycle, issues, sub-issues, relations,
comments, filters, a webhook and tags.

```bash
export AWS_ENDPOINT_URL=http://localhost:9350 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production
examples/tickets/commands/quick-start.sh
```

Any AWS SDK can sign the requests, e.g. Python with botocore:

```python
import json, botocore.session
from botocore.auth import SigV4Auth
from botocore.awsrequest import AWSRequest
import urllib.request

creds = botocore.session.get_session().get_credentials()
def call(action, body):
    req = AWSRequest(method="POST", url="http://localhost:9350/", data=json.dumps(body),
                     headers={"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": f"OpenTickets.{action}"})
    SigV4Auth(creds, "tickets", "us-east-1").add_auth(req)
    r = urllib.request.urlopen(urllib.request.Request(req.url, data=req.body, headers=dict(req.headers), method="POST"))
    return json.load(r)

print(call("ListWorkspaces", {}))
```

See [docs/tickets/api-reference.md](../../docs/tickets/api-reference.md) for every action.
