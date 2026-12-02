package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// resourceMapper describes OpenCodeDeploy requests for OpenIAM: the action is
// "codedeploy:<Action>" and the resources the ARNs named by the request
// (application, deployment group, deployment configuration, deployment),
// with their tags as aws:ResourceTag/<key>. Requests without resources
// (ListApplications, CreateDeploymentConfig) are authorized on "*".
func resourceMapper(engine *codedeploy.Engine) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		protocol, action := handlers.DetectRequest(r)
		if action == "" {
			return nil, nil
		}
		jsonBody, err := handlers.ToJSON(protocol, body)
		if err != nil {
			// Still authorize the action (on "*"); the handler then rejects
			// the malformed body.
			return &iamauth.Target{Action: action}, nil
		}
		// ParseParams reads the action from X-Amz-Target: give RPCv2
		// requests one so both protocols map the same way.
		jr := r.Clone(r.Context())
		jr.Header.Set(handlers.TargetHeader, handlers.TargetPrefix+action)
		p := iamauth.ParseParams(jr, jsonBody, handlers.TargetPrefix)
		if p.Action == "" {
			return nil, nil
		}
		tags := p.StringMap("Tags")
		if len(tags) == 0 {
			tags = p.StringMap("tags")
		}
		t := &iamauth.Target{Action: p.Action, Context: iamauth.RequestTags(tags)}
		app := param(p, "ApplicationName")
		group := param(p, "DeploymentGroupName")
		config := param(p, "DeploymentConfigName")
		deploymentID := param(p, "DeploymentId")
		arn := param(p, "ResourceArn")

		var arns []string
		switch {
		case arn != "":
			// TagResource / UntagResource / ListTagsForResource.
			arns = append(arns, arn)
		case deploymentID != "":
			if d, err := engine.GetDeployment(deploymentID); err == nil {
				arns = append(arns, engine.GroupArn(d.ApplicationName, d.DeploymentGroupName))
			}
		case app != "" && group != "":
			arns = append(arns, engine.GroupArn(app, group))
		case app != "":
			arns = append(arns, engine.ApplicationArn(app))
		case config != "":
			arns = append(arns, engine.ConfigArn(config))
		}

		for _, a := range arns {
			res := iamauth.Resource{ARN: a}
			if tags, err := engine.ListTagsForResource(a); err == nil && len(tags) > 0 {
				res.Tags = tags
			}
			t.Resources = append(t.Resources, res)
		}
		return t, nil
	}
}

// param returns a request member by its PascalCase name or the camelCase name
// the AWS SDKs send (applicationName, deploymentId, ...).
func param(p *iamauth.Params, name string) string {
	if v := p.String(name); v != "" {
		return v
	}
	return p.String(strings.ToLower(name[:1]) + name[1:])
}
