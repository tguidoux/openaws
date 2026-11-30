package main

import (
	"net/http"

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
		p := iamauth.ParseParams(r, body, handlers.TargetPrefix)
		if p.Action == "" {
			return nil, nil
		}
		t := &iamauth.Target{Action: p.Action, Context: iamauth.RequestTags(p.StringMap("Tags"))}
		app := p.String("ApplicationName")
		group := p.String("DeploymentGroupName")
		config := p.String("DeploymentConfigName")
		deploymentID := p.String("DeploymentId")
		arn := p.String("ResourceArn")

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
