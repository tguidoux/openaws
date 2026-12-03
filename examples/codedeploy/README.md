# OpenCodeDeploy Examples

Ready-to-use examples for running OpenCodeDeploy in various environments.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/codedeploy/server:codedeploy-server` |
| Docker | `docker run -p 9390:9390 -p 9391:9391 -e CODEDEPLOY__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/codedeploy-server:latest` |
| Docker Compose | `docker compose -f examples/codedeploy/docker-compose/docker-compose.yml up` |
| Local openaws stack | `bazel run //apps/docker_compose/openaws:stack.up` |
| Kubernetes (raw manifests) | `kubectl apply -f examples/codedeploy/kubernetes/k8s.yaml` |
| Helm | `helm install codedeploy deploy/helm/codedeploy --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set codedeploy.enabled=true --set codedeploy.secret.serverSecret=...` |
| Terraform (`hashicorp/aws`) | `cd examples/codedeploy/terraform && terraform init && terraform apply` |

## Calling the API

OpenCodeDeploy speaks AWS JSON 1.1 (`X-Amz-Target: OpenCodeDeploy.<Action>` or
`CodeDeploy_20141006.<Action>`) and Smithy RPCv2 CBOR, signed with SigV4 (signing name
`codedeploy`), so the AWS CLI and SDKs work with `AWS_ENDPOINT_URL`. [commands/quick-start.sh](commands/quick-start.sh) sends a signed
request with `curl --aws-sigv4`, using the credential seeded by the local `config.yaml`:

```bash
examples/codedeploy/commands/quick-start.sh
```

The quick start creates an application, a deployment group and a deployment of an inline AppSpec
revision, then lists the deployments (the server ticker advances them every 5 seconds). To drive
deployments from CI or a script instead (external lifecycle hooks, an approval gate with
`ContinueDeployment`, automatic rollback), see "External hooks, approval and rollback" in
[docs/codedeploy/README.md](../../docs/codedeploy/README.md). See
[docs/codedeploy/README.md](../../docs/codedeploy/README.md) for the full API.
