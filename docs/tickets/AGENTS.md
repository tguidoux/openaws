

## Terraform

OpenTickets has no AWS counterpart, so the `hashicorp/aws` provider has no resources for it: the web UI's
**Terraform** tab (`sharedui.TerraformRoutes` with `Unsupported:` in `apps/go/tickets/server/ui/server.go`) says so.
If a Terraform integration is added later, add a runnable `examples/tickets/terraform/main.tf` with an `example.go`
that embeds it and pass `Example: terraform.MainTF` instead (update the example and the tab when resources change);
`bazel run //tools/services:check` enforces the tab.
