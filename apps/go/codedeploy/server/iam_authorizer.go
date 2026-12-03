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
		// requests one so both protocols map the same way. It is only used
		// for the request tags (condition keys).
		jr := r.Clone(r.Context())
		jr.Header.Set(handlers.TargetHeader, handlers.TargetPrefix+action)
		p := iamauth.ParseParams(jr, jsonBody, handlers.TargetPrefix)
		tags := p.StringMap("Tags")
		if len(tags) == 0 {
			tags = p.StringMap("tags")
		}
		t := &iamauth.Target{Action: action, Context: iamauth.RequestTags(tags)}

		// Resources come from the members decoded exactly like the handler
		// does (case-insensitive, duplicates rejected), so the authorized
		// resource is the one the action changes.
		m, err := handlers.DecodeMembers(jsonBody)
		if err != nil {
			return t, nil // authorized on "*"; the handler rejects the body
		}
		var arns []string
		switch {
		case tagActions[action]:
			if m.ResourceArn != "" {
				arns = append(arns, engine.CanonicalArn(m.ResourceArn))
			}
		case m.DeploymentId != "":
			if d, err := engine.GetDeployment(m.DeploymentId); err == nil {
				arns = append(arns, engine.GroupArn(d.ApplicationName, d.DeploymentGroupName))
			}
		case m.ApplicationName != "" && m.DeploymentGroupName != "":
			arns = append(arns, engine.GroupArn(m.ApplicationName, m.DeploymentGroupName))
		case m.ApplicationName != "":
			arns = append(arns, engine.ApplicationArn(m.ApplicationName))
		case m.DeploymentConfigName != "":
			arns = append(arns, engine.ConfigArn(m.DeploymentConfigName))
		}

		for _, a := range arns {
			res := iamauth.Resource{ARN: a}
			if tags, err := engine.ListTagsForResource(a); err == nil && len(tags) > 0 {
				res.Tags = tags
			}
			t.Resources = append(t.Resources, res)
		}
		// Auto-approving a deployment is approving it: the caller also needs
		// codedeploy:ContinueDeployment on the group, so a role that can only
		// create deployments still needs a human approver.
		if action == "CreateDeployment" && (m.AutoApprove || handlers.AutoApproveRequested(r)) {
			approve := iamauth.Resource{ARN: "*", Action: "ContinueDeployment"}
			if len(t.Resources) > 0 {
				approve.ARN, approve.Tags = t.Resources[0].ARN, t.Resources[0].Tags
			}
			t.Resources = append(t.Resources, approve)
		}
		return t, nil
	}
}

// tagActions address their resource with ResourceArn; other actions ignore
// that member, so it must not decide what they are authorized on.
var tagActions = map[string]bool{"TagResource": true, "UntagResource": true, "ListTagsForResource": true}
