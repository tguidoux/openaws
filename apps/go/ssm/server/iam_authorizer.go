package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/tags"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/types"
)

// ssmResourceMapper describes SSM requests for OpenIAM: the action is
// "ssm:<Action>" and the resources are the ARNs of the parameters,
// documents, managed instances, commands and sessions the request names,
// with their tags as aws:ResourceTag/<key>.
func ssmResourceMapper(account types.Account, tagSvc *tags.Service) iamauth.Mapper {
	withTags := func(arn, resourceType, id string) iamauth.Resource {
		res := iamauth.Resource{ARN: arn}
		if tagSvc != nil && resourceType != "" {
			if list, err := tagSvc.List(resourceType, id); err == nil && len(list) > 0 {
				res.Tags = map[string]string{}
				for _, t := range list {
					res.Tags[t.Key] = t.Value
				}
			}
		}
		return res
	}
	parameter := func(name string) iamauth.Resource {
		return withTags(account.ParameterARN(name), tags.ResourceParameter, name)
	}
	document := func(name string) iamauth.Resource {
		if strings.HasPrefix(name, "arn:") {
			return iamauth.Resource{ARN: name}
		}
		return withTags(account.DocumentARN(name), tags.ResourceDocument, name)
	}
	instance := func(id string) iamauth.Resource {
		return withTags(account.ManagedInstanceARN(id), tags.ResourceManagedInstance, id)
	}
	arnOf := func(kind, id string) string {
		return "arn:aws:ssm:" + account.Region + ":" + account.AccountID + ":" + kind + "/" + id
	}

	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		p := iamauth.ParseParams(r, body, types.TargetPrefix)
		if p.Action == "" {
			return nil, nil
		}
		t := &iamauth.Target{Action: p.Action}
		add := func(res ...iamauth.Resource) { t.Resources = append(t.Resources, res...) }

		switch p.Action {
		case "PutParameter", "GetParameter", "DeleteParameter", "GetParameterHistory",
			"LabelParameterVersion", "UnlabelParameterVersion":
			name := p.String("Name")
			if i := strings.LastIndex(name, ":"); i >= 0 && !strings.HasPrefix(name, "arn:") {
				name = name[:i] // name:version / name:label selectors
			}
			add(parameter(name))
			if p.Action == "PutParameter" {
				t.Context = iamauth.RequestTags(p.StringMap("Tags"))
			}
		case "GetParameters", "DeleteParameters":
			for _, name := range p.Strings("Names") {
				if i := strings.LastIndex(name, ":"); i >= 0 {
					name = name[:i]
				}
				add(parameter(name))
			}
		case "GetParametersByPath":
			add(iamauth.Resource{ARN: account.ParameterARN(strings.TrimSuffix(p.String("Path"), "/"))})
		case "CreateDocument", "UpdateDocument", "GetDocument", "DescribeDocument", "DeleteDocument",
			"ListDocumentVersions", "UpdateDocumentDefaultVersion":
			add(document(p.String("Name")))
			if p.Action == "CreateDocument" {
				t.Context = iamauth.RequestTags(p.StringMap("Tags"))
			}
		case "DeregisterManagedInstance":
			add(instance(p.String("InstanceId")))
		case "SendCommand":
			add(document(p.String("DocumentName")))
			for _, id := range p.Strings("InstanceIds") {
				add(instance(id))
			}
		case "GetCommandInvocation":
			add(iamauth.Resource{ARN: arnOf("command", p.String("CommandId"))}, instance(p.String("InstanceId")))
		case "CancelCommand":
			add(iamauth.Resource{ARN: arnOf("command", p.String("CommandId"))})
		case "StartSession":
			add(instance(p.String("Target")))
			if doc := p.String("DocumentName"); doc != "" {
				add(document(doc))
			}
		case "ResumeSession", "TerminateSession":
			add(iamauth.Resource{ARN: arnOf("session", p.String("SessionId"))})
		case "AddTagsToResource", "RemoveTagsFromResource", "ListTagsForResource":
			id := p.String("ResourceId")
			switch p.String("ResourceType") {
			case tags.ResourceParameter:
				add(parameter(id))
			case tags.ResourceDocument:
				add(document(id))
			case tags.ResourceManagedInstance:
				add(instance(id))
			}
			if p.Action == "AddTagsToResource" {
				t.Context = iamauth.RequestTags(p.StringMap("Tags"))
			}
		}
		return t, nil
	}
}
