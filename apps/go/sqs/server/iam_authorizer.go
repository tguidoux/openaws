package main

import (
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
)

// sqsResourceMapper describes SQS requests for OpenIAM: the action is
// "sqs:<Action>" and the resource the queue ARN
// (arn:aws:sqs:<region>:<account>:<queue>), with the queue policy as the
// resource-based policy and the queue tags as aws:ResourceTag/<key>.
// Batch actions are authorized as their single-message action, like AWS.
func sqsResourceMapper(manager *queue.QueueManager, region, account string) iamauth.Mapper {
	queueARN := func(name string) string { return "arn:aws:sqs:" + region + ":" + account + ":" + name }
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		p := iamauth.ParseParams(r, body, "AmazonSQS.")
		if p.Action == "" {
			return nil, nil
		}
		action := p.Action
		switch action {
		case "SendMessageBatch":
			action = "SendMessage"
		case "DeleteMessageBatch":
			action = "DeleteMessage"
		case "ChangeMessageVisibilityBatch":
			action = "ChangeMessageVisibility"
		}
		t := &iamauth.Target{Action: action}

		name := p.String("QueueName")
		if u := p.String("QueueUrl"); u != "" {
			name = queue.ExtractQueueNameFromURL(u)
		}
		if action == "StartMessageMoveTask" || action == "ListMessageMoveTasks" {
			if arn := p.String("SourceArn"); arn != "" {
				t.Resources = []iamauth.Resource{{ARN: arn}}
				if q, err := manager.LookupQueueByArn(arn); err == nil {
					t.Resources[0].Policy, t.Resources[0].Tags = q.Attributes().Policy, q.Tags()
				}
			}
			return t, nil
		}
		if action == "CancelMessageMoveTask" {
			return t, nil
		}
		if name == "" {
			// ListQueues and friends have no resource-level permissions.
			return t, nil
		}
		res := iamauth.Resource{ARN: queueARN(name)}
		if q, err := manager.LookupQueue(name); err == nil {
			res.Policy, res.Tags = q.Attributes().Policy, q.Tags()
		}
		t.Resources = []iamauth.Resource{res}
		if action == "CreateQueue" || action == "TagQueue" {
			tags := p.StringMap("Tags")
			if len(tags) == 0 {
				tags = p.StringMap("Tag")
			}
			t.Context = iamauth.RequestTags(tags)
		}
		return t, nil
	}
}
