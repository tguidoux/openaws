// Package terraform embeds the runnable OpenIAM Terraform example (main.tf) so
// the OpenIAM web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenIAM gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/iam/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
