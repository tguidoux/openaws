# OpenECR Examples

Ready-to-use examples for running OpenECR in various environments.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/ecr/server:ecr-server` |
| Docker | `docker run -p 9390:9390 -p 9391:9391 -e ECR__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/ecr-server:latest` |
| Docker Compose | `docker compose -f examples/ecr/docker-compose/docker-compose.yml up` |
| Local openaws stack | `bazel run //apps/docker_compose/openaws:stack.up` |
| Kubernetes (raw manifests) | `kubectl apply -f examples/ecr/kubernetes/k8s.yaml` |
| Helm | `helm install ecr deploy/helm/ecr --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set ecr.enabled=true --set ecr.secret.serverSecret=...` |

## Push and pull with docker

OpenECR serves both the AWS ECR API (SigV4, `X-Amz-Target: AmazonEC2ContainerRegistry_V20150921.<Action>`)
and the OCI Distribution API (`/v2/`), so `aws ecr` and `docker` work unchanged:

```bash
export AWS_ENDPOINT_URL=http://localhost:9390
export AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=...   # from the Web UI (/credentials)

aws ecr create-repository --repository-name demo
aws ecr get-login-password | docker login --username AWS --password-stdin localhost:9390

docker tag busybox localhost:9390/demo:latest
docker push localhost:9390/demo:latest
docker pull localhost:9390/demo:latest
```

[commands/quick-start.sh](commands/quick-start.sh) runs the full flow end to end.

> Docker requires HTTPS for non-localhost registries. For a remote OpenECR configure TLS
> (`server.tls`) or add the registry to Docker's `insecure-registries` daemon setting.

## Calling the API

The AWS CLI and SDKs work against the custom endpoint with `AWS_ENDPOINT_URL`:

```bash
aws ecr describe-repositories
aws ecr describe-images --repository-name demo
aws ecr batch-delete-image --repository-name demo --image-ids imageTag=latest
```

See [docs/ecr/api-reference.md](../../docs/ecr/api-reference.md) for every implemented action.
