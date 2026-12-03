// Package terraform embeds the runnable OpenSSM Terraform example (main.tf) so
// the OpenSSM web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenSSM gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/ssm/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
