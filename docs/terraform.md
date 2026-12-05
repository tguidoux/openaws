# Terraform

openaws has no Terraform provider of its own: use the official `hashicorp/aws` provider (v5 or v6) with custom
endpoints. Each service speaks the AWS wire protocol, so the provider's resources work unchanged.

```hcl
provider "aws" {
  region     = "us-east-1"
  access_key = var.openaws_access_key
  secret_key = var.openaws_secret_key

  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
  skip_requesting_account_id  = true
  s3_use_path_style           = true

  endpoints {
    iam         = "http://localhost:9380"
    sts         = "http://localhost:9380"
    ssm         = "http://localhost:9330"
    kms         = "http://localhost:9330"
    sqs         = "http://localhost:9324"
    cloudwatch  = "http://localhost:9340"
    appconfig   = "http://localhost:9370"
    ecr         = "http://localhost:9400"
    codedeploy  = "http://localhost:9390"
    s3          = "http://localhost:9410"
    s3control   = "http://s3control.localhost:9410"
  }
}
```

Every service's web UI has a **Terraform** tab with this provider block for that service, its endpoint filled in
from the server's URL, and the service's example below (embedded from `examples/<svc>/terraform/main.tf`, so it is
always the tested example).

## Supported resources

Each service README has a **Terraform** section, and each `examples/<svc>/terraform/main.tf` is a runnable
example (tested with provider v5 and v6: apply, a clean re-plan, destroy).

| Service | Resources |
|---------|-----------|
| [OpenIAM](iam/README.md#terraform) | `aws_iam_user`, `aws_iam_group`, `aws_iam_group_membership`, `aws_iam_user_group_membership`, `aws_iam_role`, `aws_iam_instance_profile`, `aws_iam_policy`, `aws_iam_{user,group,role}_policy`, `aws_iam_*_policy_attachment`, `aws_iam_access_key`, `aws_iam_openid_connect_provider` ([example](../examples/iam/terraform/main.tf)) |
| [OpenSSM](ssm/README.md#terraform) | `aws_ssm_parameter` (String, StringList, SecureString), `aws_ssm_parameter(s_by_path)` data sources ([example](../examples/ssm/terraform/main.tf)) |
| [OpenSQS](sqs/README.md#terraform) | `aws_sqs_queue` (redrive, policy, tags, FIFO), `aws_sqs_queue_policy`, `aws_sqs_queue_redrive_policy`, `aws_sqs_queue_redrive_allow_policy` ([example](../examples/sqs/terraform/main.tf)) |
| [OpenCloudWatch](cloudwatch/README.md#terraform) | `aws_cloudwatch_metric_alarm` (incl. metric math), `aws_cloudwatch_dashboard` (incl. PromQL and Metrics Insights widgets) ([example](../examples/cloudwatch/terraform/main.tf)) |
| [OpenFlags](flags/README.md#terraform) | `aws_appconfig_application`, `aws_appconfig_environment`, `aws_appconfig_configuration_profile`, `aws_appconfig_hosted_configuration_version`, `aws_appconfig_deployment_strategy`, `aws_appconfig_deployment` ([example](../examples/flags/terraform/main.tf)) |
| [OpenECR](ecr/README.md#terraform) | `aws_ecr_repository`, `aws_ecr_repository_policy`, `aws_ecr_lifecycle_policy`, `aws_ecr_registry_policy`, `aws_ecr_pull_through_cache_rule` ([example](../examples/ecr/terraform/main.tf)) |
| [OpenCodeDeploy](codedeploy/README.md#terraform) | `aws_codedeploy_app`, `aws_codedeploy_deployment_group`, `aws_codedeploy_deployment_config` ([example](../examples/codedeploy/terraform/main.tf)) |
| [OpenS3](s3/README.md#terraform) | `aws_s3_bucket`, `aws_s3_bucket_versioning`, `aws_s3_bucket_policy`, `aws_s3_bucket_cors_configuration`, `aws_s3_object`; also the `s3` state backend ([example](../examples/s3/terraform/main.tf)) |
| OpenTickets | No AWS counterpart, so no `hashicorp/aws` resources; use the API (see [tickets](tickets/README.md)) |

## Notes

- **S3 with provider v6**: v6 reads bucket tags through the S3 Control API, which the AWS SDK sends to
  `<account-id>.<s3control endpoint host>`. Point `s3control` at OpenS3 with a host whose subdomains resolve to
  it (`*.localhost` does on most systems; otherwise use a wildcard DNS record). `skip_requesting_account_id`
  does not avoid S3 Control, so the `s3control` endpoint is required with v6. See
  [s3 API reference](s3/api-reference.md).
- **Importing SQS queues with provider v6**: v6 only imports queue URLs of the form
  `https://sqs.<region>.<domain>/<account>/<name>`. Set `sqs.nodeAddress` to such an `https://` URL (behind a TLS
  proxy) to import queues; creating and managing queues works with any address. See
  [sqs configuration](sqs/configuration.md).
- **State backend on OpenS3**:

  ```hcl
  terraform {
    backend "s3" {
      bucket                      = "tf-state"
      key                         = "prod/terraform.tfstate"
      region                      = "us-east-1"
      endpoints                   = { s3 = "http://localhost:9410" }
      use_path_style              = true
      skip_credentials_validation = true
      skip_requesting_account_id  = true
      skip_metadata_api_check     = true
      skip_region_validation      = true
    }
  }
  ```
