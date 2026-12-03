// Package terraform embeds the runnable OpenCloudWatch Terraform example (main.tf) so
// the OpenCloudWatch web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenCloudWatch gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/cloudwatch/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
