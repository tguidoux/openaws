# Grafana Alloy → OpenCloudWatch with IRSA (no access key)

Grafana Alloy pushes Prometheus metrics to OpenCloudWatch with only its Kubernetes ServiceAccount token: the AWS
SDK inside Alloy exchanges it for temporary credentials of an OpenIAM role (`AssumeRoleWithWebIdentity`, like IRSA
on EKS) and signs every `remote_write` request with SigV4 + `X-Amz-Security-Token`. No IAM user, no static key.

```mermaid
sequenceDiagram
    participant A as Alloy pod
    participant I as OpenIAM (STS)
    participant C as OpenCloudWatch
    A->>I: AssumeRoleWithWebIdentity(AWS_ROLE_ARN, ServiceAccount token)
    I-->>A: ASIA... + secret + session token (1 h, refreshed by the SDK)
    A->>C: POST /api/v1/write, SigV4 "monitoring" + X-Amz-Security-Token
    C->>I: signing key + identity of the session
    C->>C: verify signature, authorize cloudwatch:PutMetricData, store in the role's account
```

## Prerequisites

- OpenIAM and OpenCloudWatch running in the cluster with the same `openaws.token`, and OpenCloudWatch configured
  with `openaws.iam.url` (e.g. the umbrella chart: `helm install openaws deploy/helm/openaws --set iam.enabled=true
  --set cloudwatch.enabled=true ...`). This example assumes the services `openaws-iam.openaws:9380` and
  `openaws-cloudwatch.openaws:9340`.
- The cluster's ServiceAccount issuer registered in OpenIAM as an OIDC provider (see
  [docs/iam/README.md#irsa-for-kubernetes-k3s-kind-](../../../docs/iam/README.md#irsa-for-kubernetes-k3s-kind-)).

## 1. Create the role

```bash
export AWS_ENDPOINT_URL_IAM=http://localhost:9380 AWS_ENDPOINT_URL_STS=http://localhost:9380 AWS_REGION=us-east-1
ISSUER=kubernetes.default.svc   # the issuer host registered as OIDC provider

cat > trust.json <<JSON
{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
  "Principal":{"Federated":"arn:aws:iam::123456789012:oidc-provider/$ISSUER"},
  "Action":"sts:AssumeRoleWithWebIdentity",
  "Condition":{"StringEquals":{"$ISSUER:sub":"system:serviceaccount:monitoring:alloy",
                               "$ISSUER:aud":"sts.amazonaws.com"}}}]}
JSON
aws iam create-role --role-name alloy-metrics --assume-role-policy-document file://trust.json
aws iam put-role-policy --role-name alloy-metrics --policy-name push-metrics --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"cloudwatch:PutMetricData","Resource":"*"}]}'
```

Grafana reading the Prometheus API with SigV4 needs `cloudwatch:GetMetricData` instead.

## 2. Deploy Alloy

```bash
kubectl apply -f examples/cloudwatch/alloy-irsa/alloy.yaml
```

[`alloy.yaml`](alloy.yaml) runs Alloy with the IRSA environment (`AWS_ROLE_ARN`, `AWS_WEB_IDENTITY_TOKEN_FILE`,
`AWS_ENDPOINT_URL_STS`, `AWS_REGION`), a projected ServiceAccount token with audience `sts.amazonaws.com`, and this
pipeline:

```alloy
prometheus.remote_write "opencloudwatch" {
  endpoint {
    url = "http://openaws-cloudwatch.openaws:9340/api/v1/write"
    sigv4 {
      region       = "us-east-1"
      service_name = "monitoring"   // "aps" (Alloy's default) is accepted too
    }
  }
}
```

## 3. Check

```bash
kubectl -n monitoring logs deploy/alloy | grep -i remote_write   # no 401/403
curl -s --aws-sigv4 "aws:amz:us-east-1:monitoring" -u "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" \
  "http://localhost:9340/api/v1/query?query=up"
```

Requests are refused when the session expired, the session token is missing or wrong, the signing service is not
`monitoring`/`aps`, or the role lacks `cloudwatch:PutMetricData`. See
[docs/cloudwatch/intake.md](../../../docs/cloudwatch/intake.md#sigv4-and-temporary-credentials-irsa-pod-identity).
