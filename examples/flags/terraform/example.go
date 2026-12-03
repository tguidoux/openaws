// Package terraform embeds the runnable OpenFlags Terraform example (main.tf) so
// the OpenFlags web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenFlags gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/flags/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
