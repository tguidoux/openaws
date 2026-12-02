package main

import (
	"bytes"
	"context"
	"io"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// cloudwatchResourceMapper describes CloudWatch API requests for OpenIAM:
// the action is "cloudwatch:<Action>". Metric actions act on resource "*"
// (they have no resource-level permissions in AWS) with the
// cloudwatch:namespace condition key set from the request's Namespace; alarm
// and tagging actions act on the alarm ARNs
// (arn:aws:cloudwatch:<region>:<account>:alarm:<name>, with the alarm tags
// as aws:ResourceTag/<key>) and set aws:RequestTag/aws:TagKeys.
func cloudwatchResourceMapper(engine *cloudwatch.Engine, account string) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		kind, action, ok := protocol.Detect(r)
		if !ok {
			return nil, nil
		}
		clone := r.Clone(r.Context())
		clone.Body = io.NopCloser(bytes.NewReader(body))
		req, err := protocol.ReadRequest(clone, kind, action, int64(len(body))+1)
		if err != nil {
			// The handler reports the malformed request.
			return nil, nil
		}
		t := &iamauth.Target{Action: req.Action}
		var in alarmRequest
		if err := req.Decode(&in); err != nil {
			return t, nil
		}
		if names := in.alarmNames(req.Action); names != nil {
			for _, n := range names {
				t.Resources = append(t.Resources, alarmResource(engine, account, engine.AlarmARN(account, n)))
			}
		}
		switch req.Action {
		case "TagResource", "UntagResource", "ListTagsForResource":
			if in.ResourceARN != "" {
				t.Resources = []iamauth.Resource{alarmResource(engine, account, in.ResourceARN)}
			}
		}
		switch req.Action {
		case "PutMetricAlarm", "TagResource":
			tags := map[string]string{}
			for _, tag := range in.Tags {
				tags[tag.Key] = tag.Value
			}
			t.Context = iamauth.RequestTags(tags)
		case "UntagResource":
			if len(in.TagKeys) > 0 {
				t.Context = iampolicy.Context{}
				t.Context.SetMulti("aws:TagKeys", in.TagKeys)
			}
		}
		if in.Namespace != "" && req.Action != "PutMetricAlarm" {
			if t.Context == nil {
				t.Context = iampolicy.Context{}
			}
			t.Context.Set("cloudwatch:namespace", in.Namespace)
		}
		return t, nil
	}
}

// alarmRequest holds the request members the mapper reads.
type alarmRequest struct {
	Namespace   string   `json:"Namespace"`
	AlarmName   string   `json:"AlarmName"`
	AlarmNames  []string `json:"AlarmNames"`
	ResourceARN string   `json:"ResourceARN"`
	TagKeys     []string `json:"TagKeys"`
	Tags        []struct {
		Key   string `json:"Key"`
		Value string `json:"Value"`
	} `json:"Tags"`
}

// alarmNames returns the alarms an alarm action acts on ("*" when it lists
// every alarm), or nil for actions without alarm resources.
func (in alarmRequest) alarmNames(action string) []string {
	switch action {
	case "PutMetricAlarm", "SetAlarmState":
		return []string{in.AlarmName}
	case "DeleteAlarms", "EnableAlarmActions", "DisableAlarmActions":
		return in.AlarmNames
	case "DescribeAlarms":
		if len(in.AlarmNames) > 0 {
			return in.AlarmNames
		}
		return []string{"*"}
	case "DescribeAlarmHistory":
		if in.AlarmName != "" {
			return []string{in.AlarmName}
		}
		return []string{"*"}
	}
	return nil
}

// alarmResource describes an alarm with its tags (when it exists).
func alarmResource(engine *cloudwatch.Engine, account, arn string) iamauth.Resource {
	res := iamauth.Resource{ARN: arn}
	if acct, name, err := engine.ParseAlarmARN(arn); err == nil && acct == account && name != "*" {
		if a, err := engine.GetAlarm(acct, name); err == nil && len(a.Tags) > 0 {
			res.Tags = map[string]string{}
			for _, t := range a.Tags {
				res.Tags[t.Key] = t.Value
			}
		}
	}
	return res
}

// intakeIAM authenticates intake API keys with OpenIAM and requires
// cloudwatch:PutMetricData (the intakes write metrics; the Prometheus query
// API shares the same keys).
func intakeIAM(iam *iamauth.Enforcement, account string) func(ctx context.Context, keyID, secret string) (string, error) {
	return func(ctx context.Context, keyID, secret string) (string, error) {
		id, err := iam.CheckKey(ctx, nil, keyID, secret, "PutMetricData", "*", nil)
		if err != nil {
			return "", err
		}
		if id.Account != "" {
			return id.Account, nil
		}
		return account, nil
	}
}
