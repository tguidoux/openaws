

## Terraform

The web UI's **Terraform** tab (`sharedui.TerraformRoutes` in `apps/go/codedeploy/server/ui/server.go`) shows the
`hashicorp/aws` provider block pointed at this server and the runnable
[examples/codedeploy/terraform/main.tf](../../examples/codedeploy/terraform/main.tf), embedded by
`examples/codedeploy/terraform/example.go`, so the tab always shows the tested example. **When OpenCodeDeploy's Terraform resources
change, update the Terraform example (and so the tab)**, the `## Terraform` section of [README.md](README.md) and
[docs/terraform.md](../terraform.md); re-run it with `terraform apply`, a clean `terraform plan` and
`terraform destroy` on provider v5 and v6. `bazel run //tools/services:check` enforces the tab and the example.
