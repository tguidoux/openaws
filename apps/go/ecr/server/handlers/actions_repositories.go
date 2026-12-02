package handlers

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

func init() {
	register("CreateRepository", createRepository)
	register("DescribeRepositories", describeRepositories)
	register("DeleteRepository", deleteRepository)
	register("PutImageTagMutability", putImageTagMutability)
	register("PutImageScanningConfiguration", putImageScanningConfiguration)
	register("TagResource", tagResource)
	register("UntagResource", untagResource)
	register("ListTagsForResource", listTagsForResource)
}

func createRepository(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName      string            `json:"repositoryName"`
		ImageTagMutability  string            `json:"imageTagMutability"`
		ImageScanningConfiguration *struct {
			ScanOnPush bool `json:"scanOnPush"`
		} `json:"imageScanningConfiguration"`
		EncryptionConfiguration *struct {
			EncryptionType string `json:"encryptionType"`
			KmsKey         string `json:"kmsKey"`
		} `json:"encryptionConfiguration"`
		Tags []struct {
		Key   string `json:"Key"`
		Value string `json:"Value"`
	} `json:"tags"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	scanOnPush := in.ImageScanningConfiguration != nil && in.ImageScanningConfiguration.ScanOnPush
	encryptionType, kmsKey := "AES256", ""
	if in.EncryptionConfiguration != nil {
		encryptionType, kmsKey = in.EncryptionConfiguration.EncryptionType, in.EncryptionConfiguration.KmsKey
	}
	tags := map[string]string{}
	for _, tag := range in.Tags {
		if tag.Key != "" {
			tags[tag.Key] = tag.Value
		}
	}
	repo, err := h.engine.CreateRepository(ctx, ecr.CreateRepositoryInput{
		RepositoryName:     in.RepositoryName,
		ImageTagMutability: in.ImageTagMutability,
		ScanOnPush:         scanOnPush,
		EncryptionType:     encryptionType,
		EncryptionKMSKey:   kmsKey,
		Tags:               tags,
	})
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"repository": repositoryView(repo, scanOnPush)}, nil
}

func describeRepositories(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryNames []string `json:"repositoryNames"`
		NextToken       string   `json:"nextToken"`
		MaxResults      int      `json:"maxResults"`
		RegistryID      string   `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	repos, nextToken, err := h.engine.ListRepositories(ctx, in.MaxResults, in.NextToken, in.RepositoryNames, "")
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]any, 0, len(repos))
	for _, repo := range repos {
		out = append(out, repositoryView(&repo, repo.ScanOnPush))
	}
	return map[string]any{"repositories": out, "nextToken": nextToken}, nil
}

func deleteRepository(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		Force          bool   `json:"force"`
		RegistryID     string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.DeleteRepository(ctx, in.RepositoryName, in.Force); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"repository": map[string]any{
		"repositoryName": in.RepositoryName, "registryId": h.engine.AccountID(),
	}}, nil
}

func putImageTagMutability(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName     string `json:"repositoryName"`
		ImageTagMutability string `json:"imageTagMutability"`
		RegistryID         string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	repo, err := h.engine.PutImageTagMutability(ctx, in.RepositoryName, in.ImageTagMutability)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"repositoryName":     repo.RepositoryName,
		"registryId":         repo.RegistryID,
		"imageTagMutability": repo.ImageTagMutability,
	}, nil
}

func putImageScanningConfiguration(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		ImageScanningConfiguration *struct {
			ScanOnPush bool `json:"scanOnPush"`
		} `json:"imageScanningConfiguration"`
		RegistryID string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	scanOnPush := in.ImageScanningConfiguration != nil && in.ImageScanningConfiguration.ScanOnPush
	repo, err := h.engine.PutImageScanningConfiguration(ctx, in.RepositoryName, scanOnPush)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"repositoryName": repo.RepositoryName,
		"registryId":     repo.RegistryID,
		"imageScanningConfiguration": map[string]any{"scanOnPush": repo.ScanOnPush},
	}, nil
}

func tagResource(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ResourceArn string            `json:"resourceArn"`
		Tags        map[string]string `json:"tags"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.TagResource(ctx, in.ResourceArn, in.Tags); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{}, nil
}

func untagResource(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ResourceArn string   `json:"resourceArn"`
		TagKeys     []string `json:"tagKeys"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if err := h.engine.UntagResource(ctx, in.ResourceArn, in.TagKeys); err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{}, nil
}

func listTagsForResource(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		ResourceArn string `json:"resourceArn"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	tags, err := h.engine.ListTagsForResource(ctx, in.ResourceArn)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]string, 0, len(tags))
	for k, v := range tags {
		out = append(out, map[string]string{"Key": k, "Value": v})
	}
	return map[string]any{"tags": out}, nil
}

// repositoryView renders a repository in the ECR wire shape.
func repositoryView(repo *ecr.Repository, scanOnPush bool) map[string]any {
	view := map[string]any{
		"repositoryArn":      repo.RepositoryArn,
		"registryId":         repo.RegistryID,
		"repositoryName":      repo.RepositoryName,
		"repositoryUri":      repo.RepositoryURI,
		"createdAt":          ecr.NewTime(repo.CreatedAt),
		"imageTagMutability": repo.ImageTagMutability,
	}
	// AWS always returns both configurations; Terraform reads them to detect drift.
	view["imageScanningConfiguration"] = map[string]any{"scanOnPush": scanOnPush}
	encryption := map[string]any{"encryptionType": "AES256"}
	if repo.EncryptionType != "" && repo.EncryptionType != "AES256" {
		encryption = map[string]any{"encryptionType": repo.EncryptionType, "kmsKey": repo.EncryptionKMSKey}
	}
	view["encryptionConfiguration"] = encryption
	return view
}
