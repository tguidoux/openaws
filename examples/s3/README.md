# OpenS3 Examples

Ready-to-use examples for running OpenS3 in various environments.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/s3/server:s3-server` |
| Docker | `docker run -p 9410:9410 -p 9411:9411 -e S3__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/s3-server:latest` |
| Docker Compose | `docker compose -f examples/s3/docker-compose/docker-compose.yml up` |
| Local openaws stack | `bazel run //apps/docker_compose/openaws:stack.up` |
| Kubernetes (raw manifests) | `kubectl apply -f examples/s3/kubernetes/k8s.yaml` |
| Helm | `helm install s3 deploy/helm/s3 --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set s3.enabled=true --set s3.secret.serverSecret=...` |
| Terraform (`hashicorp/aws`) | `cd examples/s3/terraform && terraform init && terraform apply` |

## Calling the API

OpenS3 speaks the Amazon S3 REST API signed with SigV4, so the AWS CLI and SDKs work unchanged.
[commands/quick-start.sh](commands/quick-start.sh) walks through buckets, uploads (including multipart),
versioning, tagging and presigned URLs with the AWS CLI, using the credential seeded by the local
`config.yaml`:

```bash
examples/s3/commands/quick-start.sh
```

SDK clients need path-style addressing unless `s3.baseDomains` is configured, e.g. with Go:

```go
client := s3.NewFromConfig(cfg, func(o *s3.Options) {
    o.BaseEndpoint = aws.String("http://localhost:9410")
    o.UsePathStyle = true
})
```
