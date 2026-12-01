package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// resourceMapper describes OpenECR requests for OpenIAM. ECR actions are
// authorized as "ecr:<Action>" on the repository ARN
// (arn:aws:ecr:<region>:<account>:repository/<name>); the repository policy
// is the resource-based policy and the repository tags are the
// aws:ResourceTag/<key> condition keys. Registry-level actions (DescribeRegistry,
// PutRegistryPolicy, ...) are authorized on "*". The OCI Distribution
// endpoint (/v2/) is not described here: it is exempt from SigV4,
// authenticated by the ECR authorization token and authorized per request
// with the same repository resources (registry_auth.go).
func resourceMapper(engine *ecr.Engine) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		p := iamauth.ParseParams(r, body, handlers.TargetPrefix)
		if p.Action == "" {
			return nil, nil
		}
		t := &iamauth.Target{Action: p.Action}
		var in struct {
			RepositoryName string            `json:"repositoryName"`
			RepositoryNames []string         `json:"repositoryNames"`
			ImageIds       []ecr.ImageIdentifier `json:"imageIds"`
			ResourceArn    string            `json:"resourceArn"`
			Tags           map[string]string `json:"tags"`
		}
		_ = json.Unmarshal(body, &in)

		names := repositoryNames(p, in)
		for _, name := range names {
			t.Resources = append(t.Resources, repositoryResource(r, engine, name))
		}
		if in.ResourceArn != "" {
			res := iamauth.Resource{ARN: in.ResourceArn}
			if tags, err := engine.ListTagsForResource(r.Context(), in.ResourceArn); err == nil && len(tags) > 0 {
				res.Tags = tags
			}
			t.Resources = append(t.Resources, res)
		}
		t.Context = iamauth.RequestTags(in.Tags)
		return t, nil
	}
}

// repositoryResource describes a repository for OpenIAM: its ARN, its
// repository policy (resource-based policy) and its tags.
func repositoryResource(r *http.Request, engine *ecr.Engine, name string) iamauth.Resource {
	res := iamauth.Resource{ARN: engine.RepositoryArn(name)}
	if policy := engine.RepositoryPolicy(r.Context(), name); policy != "" {
		res.Policy = policy
	}
	if tags, err := engine.ListTagsForResource(r.Context(), res.ARN); err == nil && len(tags) > 0 {
		res.Tags = tags
	}
	return res
}

// repositoryNames returns the repositories an action acts on.
func repositoryNames(p *iamauth.Params, in struct {
	RepositoryName  string               `json:"repositoryName"`
	RepositoryNames []string            `json:"repositoryNames"`
	ImageIds       []ecr.ImageIdentifier `json:"imageIds"`
	ResourceArn    string               `json:"resourceArn"`
	Tags           map[string]string    `json:"tags"`
}) []string {
	var names []string
	if in.RepositoryName != "" {
		names = append(names, in.RepositoryName)
	}
	for _, n := range in.RepositoryNames {
		if n != "" {
			names = append(names, n)
		}
	}
	// Actions that address a repository through the registry ARN.
	if arn := p.String("ResourceArn"); arn != "" && strings.Contains(arn, ":repository/") {
		if _, name, found := strings.Cut(arn, ":repository/"); found {
			names = append(names, name)
		}
	}
	return names
}

