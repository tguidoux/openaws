// Package terraform embeds the runnable OpenS3 Terraform example (main.tf) so
// the OpenS3 web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenS3 gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/s3/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
