# OpenIAM Examples

Ready-to-use examples for running OpenIAM and enforcing it on the other openaws services.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `OPENAWS__TOKEN=t bazel run //apps/go/iam/server:iam-server` |
| Enforce on a service | `OPENAWS__TOKEN=t OPENAWS__IAM__URL=http://localhost:9380 bazel run //apps/go/sqs/server:sqs-server` |
| Docker Compose (OpenIAM + SQS) | `docker compose -f examples/iam/docker-compose/docker-compose.yml up` |
| Local openaws stack | `OPENAWS_IAM_URL=http://iam:9380 bazel run //apps/docker_compose/openaws:stack.up` |
| Kubernetes (raw manifests) | `kubectl apply -f examples/iam/kubernetes/k8s.yaml` |
| Helm | `helm install iam deploy/helm/iam --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella, enforced everywhere) | `helm install openaws deploy/helm/openaws --set global.openaws.token.value=$(openssl rand -hex 32) --set iam.enabled=true --set iam.secret.serverSecret=... --set global.openaws.iamEnabled=true --set sqs.enabled=true ...` |
| Terraform (`hashicorp/aws`) | `cd examples/iam/terraform && terraform init && terraform apply` |

## Walkthrough

[commands/quick-start.sh](commands/quick-start.sh) uses the AWS CLI against OpenIAM and OpenSQS to:

1. check the root identity (`sts get-caller-identity`);
2. create a user and an access key;
3. show `AccessDenied` on SQS, attach a policy scoped to `dev-*` queues, and use them;
4. simulate the user's policies;
5. assume a read-only role and use its temporary credentials.

```bash
docker compose -f examples/iam/docker-compose/docker-compose.yml up -d
examples/iam/commands/quick-start.sh
```

[docker-compose/iam-config.yaml](docker-compose/iam-config.yaml) seeds a policy, a group, a user
`app` (key `AKIAEXAMPLEAPP000001`) allowed to send to `orders*` queues, and a role `queue-reader`
that `app` can assume. See [docs/iam](../../docs/iam/README.md) for the full reference.
