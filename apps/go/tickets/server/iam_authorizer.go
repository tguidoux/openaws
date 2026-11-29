package main

import (
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// ticketsResourceFields are the request members naming a resource, most
// specific first: a request is authorized on the first one present.
var ticketsResourceFields = []struct{ field, resourceType string }{
	{"IssueId", types.ResourceIssue},
	{"ProjectId", types.ResourceProject},
	{"CycleId", types.ResourceCycle},
	{"WebhookId", types.ResourceWebhook},
	{"LabelId", types.ResourceLabel},
	{"MemberId", types.ResourceMember},
	{"TeamId", types.ResourceTeam},
	{"WorkspaceId", types.ResourceWorkspace},
}

// ticketsResourceMapper describes OpenTickets requests for OpenIAM: the
// action is "tickets:<Action>" and the resource the ARN of the most specific
// resource named by the request (arn:aws:tickets:<region>:<account>:<type>/<id>),
// with its tags as aws:ResourceTag/<key>. Requests without a resource
// (CreateWorkspace, ListWorkspaces) are authorized on "*".
func ticketsResourceMapper(engine *tickets.Engine, account types.Account) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		p := iamauth.ParseParams(r, body, types.TargetPrefix)
		if p.Action == "" {
			return nil, nil
		}
		t := &iamauth.Target{Action: p.Action}
		arn := p.String("ResourceArn")
		if arn == "" {
			for _, f := range ticketsResourceFields {
				if id := p.String(f.field); id != "" {
					arn = account.ARN(f.resourceType, id)
					break
				}
			}
		}
		if arn != "" {
			res := iamauth.Resource{ARN: arn}
			if out, err := engine.ListTagsForResource(r.Context(), &tickets.ListTagsForResourceInput{ResourceArn: arn}); err == nil && len(out.Tags) > 0 {
				res.Tags = map[string]string{}
				for _, tag := range out.Tags {
					res.Tags[tag.Key] = tag.Value
				}
			}
			t.Resources = []iamauth.Resource{res}
		}
		t.Context = iamauth.RequestTags(p.StringMap("Tags"))
		return t, nil
	}
}
