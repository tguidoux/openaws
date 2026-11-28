# OpenFlags Examples

Ready-to-use examples for running OpenFlags in various environments.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/flags/server:flags-server` |
| Docker | `docker run -p 9340:9340 ghcr.io/tguidoux/openaws/flags-server:latest` |
| Helm | `helm install flags deploy/helm/flags --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set flags.enabled=true --set flags.secret.serverSecret=...` |

## AWS CLI

```bash
export AWS_DEFAULT_REGION=us-east-1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
aws --endpoint-url http://localhost:9340 --no-sign-request flags <action>
```

The scaffold returns a valid AWS `UnknownOperationException` error for every action until real
actions are implemented; see [docs/flags/README.md](../../docs/flags/README.md).
