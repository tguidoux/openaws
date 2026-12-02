package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/sns/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

// resourceMapper describes OpenSNS requests for OpenIAM, like AWS SNS: the
// action is "sns:<Action>" and the resource the topic ARN (with the topic
// policy as resource-based policy and the topic tags as
// aws:ResourceTag/<key>), the platform application or endpoint ARN, or "*"
// for list and account-level actions. Subscription actions are authorized
// on the subscription's topic. Extension routes map to sns:Publish
// (user publish), sns:ListEndpointsByPlatformApplication (user endpoints),
// sns:GetDeliveryLog and sns:CreateAppKeyUserToken.
func resourceMapper(engine *sns.Engine) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		if strings.HasPrefix(r.URL.Path, handlers.ExtensionPrefix) {
			return extensionTarget(engine, r), nil
		}
		p := iamauth.ParseParams(r, body, handlers.TargetPrefix)
		if p.Action == "" {
			return nil, nil
		}
		t := &iamauth.Target{Action: p.Action}
		arn := ""
		for _, name := range []string{"TopicArn", "ResourceArn", "PlatformApplicationArn", "EndpointArn", "TargetArn"} {
			if v := p.String(name); v != "" {
				arn = v
				break
			}
		}
		if p.Action == "CreateTopic" {
			arn = engine.TopicARN(p.String("Name"))
			t.Context = iamauth.RequestTags(p.StringMap("Tags.member"))
			if len(t.Context) == 0 {
				t.Context = iamauth.RequestTags(p.StringMap("Tags"))
			}
		}
		if p.Action == "TagResource" {
			t.Context = iamauth.RequestTags(p.StringMap("Tags.member"))
			if len(t.Context) == 0 {
				t.Context = iamauth.RequestTags(p.StringMap("Tags"))
			}
		}
		if sub := p.String("SubscriptionArn"); sub != "" && arn == "" {
			if parsed := engine.ParseARN(sub); parsed.Kind == sns.ARNSubscription {
				arn = engine.TopicARN(parsed.Topic)
			}
		}
		if arn == "" {
			return t, nil
		}
		t.Resources = []iamauth.Resource{resource(engine, arn)}
		return t, nil
	}
}

// resource describes an SNS resource for policy evaluation.
func resource(engine *sns.Engine, arn string) iamauth.Resource {
	res := iamauth.Resource{ARN: arn}
	if parsed := engine.ParseARN(arn); parsed.Kind == sns.ARNTopic {
		if topic, err := engine.GetTopic(arn); err == nil {
			res.Policy, res.Tags = topic.Attributes["Policy"], topic.Tags
		}
	}
	return res
}

func extensionTarget(engine *sns.Engine, r *http.Request) *iamauth.Target {
	path := strings.TrimPrefix(r.URL.Path, handlers.ExtensionPrefix)
	switch {
	case strings.HasPrefix(path, "users/") && strings.HasSuffix(path, "/publish"):
		user := strings.TrimSuffix(strings.TrimPrefix(path, "users/"), "/publish")
		return &iamauth.Target{Action: "Publish", Resources: []iamauth.Resource{{ARN: engine.UserARN(user)}}}
	case strings.HasPrefix(path, "users/"):
		return &iamauth.Target{Action: "ListEndpointsByPlatformApplication"}
	case strings.HasPrefix(path, "deliveries"):
		return &iamauth.Target{Action: "GetDeliveryLog"}
	case strings.HasPrefix(path, "appkeys/"):
		return &iamauth.Target{Action: "CreateAppKeyUserToken"}
	}
	return nil
}
