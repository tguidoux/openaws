// Package terraform embeds the runnable OpenSQS Terraform example (main.tf) so
// the OpenSQS web UI's Terraform page shows exactly this file and cannot drift
// from it. Update main.tf when OpenSQS gains or changes Terraform resources.
package terraform

import _ "embed"

// MainTF is the content of examples/sqs/terraform/main.tf.
//
//go:embed main.tf
var MainTF string
