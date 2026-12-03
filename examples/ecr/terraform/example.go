// Package terraform embeds the runnable OpenECR Terraform example (main.tf) so
// the OpenECR web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenECR gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/ecr/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
