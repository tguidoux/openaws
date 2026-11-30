package handlers

import (
	"context"
	"encoding/base64"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

func init() {
	register("GetAuthorizationToken", getAuthorizationToken)
	register("SetRepositoryPolicy", setRepositoryPolicy)
	register("GetRepositoryPolicy", getRepositoryPolicy)
	register("DeleteRepositoryPolicy", deleteRepositoryPolicy)
	register("PutLifecyclePolicy", putLifecyclePolicy)
	register("GetLifecyclePolicy", getLifecyclePolicy)
	register("DeleteLifecyclePolicy", deleteLifecyclePolicy)
	register("StartLifecyclePolicyPreview", startLifecyclePolicyPreview)
	register("GetLifecyclePolicyPreview", getLifecyclePolicyPreview)
}

func getAuthorizationToken(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RegistryIDs []string `json:"registryIds"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	// The token is issued for the caller; the access key comes from the
	// request context (set by the auth middleware) or defaults to the
	// account root.
	accessKeyID := callerAccessKey(ctx)
	token, err := h.engine.NewAuthorizationToken(accessKeyID)
	if err != nil {
		return nil, apiErr(err)
	}
	authorization := base64.StdEncoding.EncodeToString([]byte("AWS:" + token.Token))
	return map[string]any{"authorizationData": []map[string]any{{
		"authorizationToken": authorization,
		"proxyEndpoint":      "https://" + token.ProxyURL,
		"expiresAt":          ecr.NewTime(token.ExpiresAt),
	}}}, nil
}

// callerAccessKey extracts the access key of the caller from the request
// context (set by the SigV4 middleware via WithCredential).
func callerAccessKey(ctx context.Context) string {
	if cred := credentialFromContext(ctx); cred != nil {
		return cred.AccessKeyID
	}
	return "anonymous"
}

func setRepositoryPolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		PolicyText     string `json:"policyText"`
		Force          bool   `json:"force"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.SetRepositoryPolicy(ctx, in.RepositoryName, in.PolicyText, in.Force); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"policyText":     in.PolicyText,
	}, nil
}

func getRepositoryPolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	policy, err := h.engine.GetRepositoryPolicy(ctx, in.RepositoryName)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"policyText":     policy,
	}, nil
}

func deleteRepositoryPolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.DeleteRepositoryPolicy(ctx, in.RepositoryName); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"policyText":     "",
	}, nil
}

func putLifecyclePolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		LifecyclePolicyText string `json:"lifecyclePolicyText"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.PutLifecyclePolicy(ctx, in.RepositoryName, in.LifecyclePolicyText); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"lifecyclePolicyText": in.LifecyclePolicyText,
	}, nil
}

func getLifecyclePolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	policy, err := h.engine.GetLifecyclePolicy(ctx, in.RepositoryName)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"lifecyclePolicyText": policy,
	}, nil
}

func deleteLifecyclePolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.DeleteLifecyclePolicy(ctx, in.RepositoryName); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"lastEvaluatedAt": nil,
	}, nil
}

func startLifecyclePolicyPreview(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		LifecyclePolicyText string `json:"lifecyclePolicyText"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	previewID, err := h.engine.StartLifecyclePolicyPreview(ctx, in.RepositoryName, in.LifecyclePolicyText)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"lifecyclePolicyText": in.LifecyclePolicyText,
		"status":         ecr.PreviewComplete,
		"previewId":      previewID,
	}, nil
}

func getLifecyclePolicyPreview(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		PreviewID      string `json:"previewId"`
		NextToken      string `json:"nextToken"`
		MaxResults     int    `json:"maxResults"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	preview, err := h.engine.GetLifecyclePolicyPreview(ctx, in.RepositoryName, in.PreviewID, in.MaxResults, in.NextToken)
	if err != nil {
		return nil, apiErr(err)
	}
	refs := make([]map[string]any, 0, len(preview.Rules[0].ImageReferences))
	for _, ref := range preview.Rules[0].ImageReferences {
		refs = append(refs, map[string]any{
			"imageDigest":   ref.ImageDigest,
			"imageTags":     ref.ImageTags,
			"imagePushedAt": ecr.NewTime(ref.ImagePushedAt),
		})
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"status":         preview.Status,
		"previewId":      preview.ID,
		"nextToken":      preview.NextToken,
		"previewResults": []map[string]any{{
			"rulePriority": preview.Rules[0].RuleID,
			"action":       map[string]any{"type": preview.Rules[0].Action.Type},
			"imageReferences": refs,
			"applied":      preview.Rules[0].Applied,
		}},
	}, nil
}

