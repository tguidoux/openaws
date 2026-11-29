package main

import (
	"bytes"
	"context"
	"io"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// cloudwatchResourceMapper describes CloudWatch API requests for OpenIAM:
// the action is "cloudwatch:<Action>" on resource "*" (CloudWatch metric
// actions have no resource-level permissions in AWS), with the
// cloudwatch:namespace condition key set from the request's Namespace.
func cloudwatchResourceMapper() iamauth.Mapper {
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
		var in struct {
			Namespace string `json:"Namespace" cbor:"Namespace"`
		}
		if err := req.Decode(&in); err == nil && in.Namespace != "" {
			t.Context = iampolicy.Context{}
			t.Context.Set("cloudwatch:namespace", in.Namespace)
		}
		return t, nil
	}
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
