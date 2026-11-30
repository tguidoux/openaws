package handlers

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

func init() {
	register("DescribeRegistry", describeRegistry)
	register("PutRegistryPolicy", putRegistryPolicy)
	register("GetRegistryPolicy", getRegistryPolicy)
	register("DeleteRegistryPolicy", deleteRegistryPolicy)
	register("PutReplicationConfiguration", putReplicationConfiguration)
	register("GetRegistryScanningConfiguration", getRegistryScanningConfiguration)
	register("PutRegistryScanningConfiguration", putRegistryScanningConfiguration)
	register("CreatePullThroughCacheRule", createPullThroughCacheRule)
	register("DescribePullThroughCacheRules", describePullThroughCacheRules)
	register("UpdatePullThroughCacheRule", updatePullThroughCacheRule)
	register("DeletePullThroughCacheRule", deletePullThroughCacheRule)
	register("ValidatePullThroughCacheRule", validatePullThroughCacheRule)
}

func describeRegistry(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	settings, err := h.engine.DescribeRegistry(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	out := map[string]any{
		"registryId":     settings.RegistryID,
		"registryArn":    settings.RegistryArn,
		"scanningConfiguration": map[string]any{
			"scanType":  settings.ScanType,
			"scanRules": settings.ScanRules,
		},
	}
	if settings.Policy != "" {
		out["registryPolicy"] = map[string]any{"policyText": settings.Policy}
	}
	return out, nil
}

func putRegistryPolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		PolicyText string `json:"policyText"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.PutRegistryPolicy(ctx, in.PolicyText); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"registryId": h.engine.AccountID(), "policyText": in.PolicyText}, nil
}

func getRegistryPolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	policy, err := h.engine.GetRegistryPolicy(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"registryId": h.engine.AccountID(), "policyText": policy}, nil
}

func deleteRegistryPolicy(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	if err := h.engine.DeleteRegistryPolicy(ctx); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"registryId": h.engine.AccountID(), "policyText": ""}, nil
}

func putReplicationConfiguration(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ReplicationConfiguration string `json:"replicationConfiguration"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.PutReplicationConfiguration(ctx, in.ReplicationConfiguration); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"replicationConfiguration": in.ReplicationConfiguration}, nil
}

func getRegistryScanningConfiguration(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	scanType, rules, err := h.engine.GetRegistryScanningConfiguration(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	if scanType == "" {
		scanType = "BASIC"
	}
	return map[string]any{
		"registryId": h.engine.AccountID(),
		"scanningConfiguration": map[string]any{"scanType": scanType, "scanRules": rules},
	}, nil
}

func putRegistryScanningConfiguration(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ScanType string          `json:"scanType"`
		Rules    []ecr.ScanRule  `json:"rules"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.PutRegistryScanningConfiguration(ctx, in.ScanType, in.Rules); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId": h.engine.AccountID(),
		"scanningConfiguration": map[string]any{"scanType": in.ScanType, "scanRules": in.Rules},
	}, nil
}

func createPullThroughCacheRule(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ECRRepositoryPrefix string `json:"ecrRepositoryPrefix"`
		UpstreamRegistryURL string `json:"upstreamRegistryUrl"`
		CredentialARN       string `json:"credentialArn"`
		UpstreamRepository  string `json:"upstreamRepository"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	rule, err := h.engine.CreatePullThroughCacheRule(ctx, in.ECRRepositoryPrefix, in.UpstreamRegistryURL, in.CredentialARN, in.UpstreamRepository)
	if err != nil {
		return nil, apiErr(err)
	}
	return pullThroughRuleView(rule), nil
}

func describePullThroughCacheRules(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ECRRepositoryPrefixes []string `json:"ecrRepositoryPrefixes"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	rules, err := h.engine.DescribePullThroughCacheRules(ctx, in.ECRRepositoryPrefixes)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]any, 0, len(rules))
	for i := range rules {
		out = append(out, pullThroughRuleView(&rules[i]))
	}
	return map[string]any{"pullThroughCacheRules": out}, nil
}

func updatePullThroughCacheRule(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ECRRepositoryPrefix string `json:"ecrRepositoryPrefix"`
		CredentialARN       string `json:"credentialArn"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	rule, err := h.engine.UpdatePullThroughCacheRule(ctx, in.ECRRepositoryPrefix, in.CredentialARN)
	if err != nil {
		return nil, apiErr(err)
	}
	return pullThroughRuleView(rule), nil
}

func deletePullThroughCacheRule(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ECRRepositoryPrefix string `json:"ecrRepositoryPrefix"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.DeletePullThroughCacheRule(ctx, in.ECRRepositoryPrefix); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"ecrRepositoryPrefix": in.ECRRepositoryPrefix}, nil
}

func validatePullThroughCacheRule(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ECRRepositoryPrefix string `json:"ecrRepositoryPrefix"`
		UpstreamRegistryURL string `json:"upstreamRegistryUrl"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.ValidatePullThroughCacheRule(ctx, in.ECRRepositoryPrefix, in.UpstreamRegistryURL); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"ecrRepositoryPrefix": in.ECRRepositoryPrefix, "upstreamRegistryUrl": in.UpstreamRegistryURL}, nil
}

func pullThroughRuleView(rule *ecr.PullThroughRule) map[string]any {
	view := map[string]any{
		"ecrRepositoryPrefix": rule.ECRRepositoryPrefix,
		"upstreamRegistryUrl": rule.UpstreamRegistryURL,
		"createdAt":           ecr.NewTime(rule.CreatedAt),
		"updatedAt":           ecr.NewTime(rule.UpdatedAt),
	}
	if rule.CredentialARN != "" {
		view["credentialArn"] = rule.CredentialARN
	}
	if rule.UpstreamRepository != "" {
		view["upstreamRepository"] = rule.UpstreamRepository
	}
	return view
}
