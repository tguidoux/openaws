package handlers

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

func init() {
	register("ListImages", listImages)
	register("DescribeImages", describeImages)
	register("BatchGetImage", batchGetImage)
	register("BatchDeleteImage", batchDeleteImage)
	register("PutImage", putImage)
	register("BatchCheckLayerAvailability", batchCheckLayerAvailability)
	register("GetDownloadUrlForLayer", getDownloadURLForLayer)
	register("StartImageScan", startImageScan)
	register("DescribeImageScanFindings", describeImageScanFindings)
}

func listImages(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		NextToken      string `json:"nextToken"`
		MaxResults     int    `json:"maxResults"`
		Filter         *struct {
			TagStatus string `json:"tagStatus"`
		} `json:"filter"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	images, nextToken, err := h.engine.ListImages(ctx, in.RepositoryName, in.MaxResults, in.NextToken, "", "")
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]any, 0, len(images))
	for _, img := range images {
		id := map[string]any{"imageDigest": img.ImageDigest}
		if img.ImageTag != "" {
			id["imageTag"] = img.ImageTag
		}
		out = append(out, id)
	}
	return map[string]any{"imageIds": out, "nextToken": nextToken}, nil
}

func describeImages(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string                `json:"repositoryName"`
		RegistryID     string                `json:"registryId"`
		ImageIDs       []ecr.ImageIdentifier  `json:"imageIds"`
		NextToken      string                `json:"nextToken"`
		MaxResults     int                   `json:"maxResults"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	images, nextToken, err := h.engine.DescribeImages(ctx, in.RepositoryName, in.MaxResults, in.NextToken, in.ImageIDs)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]any, 0, len(images))
	for _, img := range images {
		out = append(out, imageView(&img))
	}
	return map[string]any{"imageDetails": out, "nextToken": nextToken}, nil
}

func batchGetImage(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string               `json:"repositoryName"`
		RegistryID     string               `json:"registryId"`
		ImageIDs       []ecr.ImageIdentifier `json:"imageIds"`
		AcceptedMediaTypes []string          `json:"acceptedMediaTypes"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	images, failures, err := h.engine.BatchGetImage(ctx, in.RepositoryName, in.ImageIDs, in.AcceptedMediaTypes)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]any, 0, len(images))
	for _, img := range images {
		out = append(out, map[string]any{
			"registryId":     img.RegistryID,
			"repositoryName": img.RepositoryName,
			"imageId":        imageIDView(&img),
			"imageManifest":  img.ImageManifest,
			"imageManifestMediaType": img.MediaType,
		})
	}
	fails := make([]map[string]any, 0, len(failures))
	for _, f := range failures {
		fails = append(fails, map[string]any{
			"imageId":       imageIDViewOf(f.ImageID),
			"errorCode":     f.ErrorCode,
			"failureReason": f.FailureReason,
		})
	}
	return map[string]any{"images": out, "failures": fails}, nil
}

func batchDeleteImage(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string               `json:"repositoryName"`
		RegistryID     string               `json:"registryId"`
		ImageIDs       []ecr.ImageIdentifier `json:"imageIds"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	deleted, failures, err := h.engine.BatchDeleteImage(ctx, in.RepositoryName, in.ImageIDs)
	if err != nil {
		return nil, apiErr(err)
	}
	ids := make([]map[string]any, 0, len(deleted))
	for _, id := range deleted {
		ids = append(ids, imageIDViewOf(id))
	}
	fails := make([]map[string]any, 0, len(failures))
	for _, f := range failures {
		fails = append(fails, map[string]any{
			"imageId":       imageIDViewOf(f.ImageID),
			"errorCode":     f.ErrorCode,
			"failureReason": f.FailureReason,
		})
	}
	return map[string]any{"imageIds": ids, "failures": fails}, nil
}

func putImage(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		ImageManifest  string `json:"imageManifest"`
		ImageTag       string `json:"imageTag"`
		ImageDigest    string `json:"imageDigest"`
		ImageManifestMediaType string `json:"imageManifestMediaType"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	img, err := h.engine.PutImage(ctx, ecr.PutImageInput{
		RepositoryName: in.RepositoryName,
		ImageManifest:  in.ImageManifest,
		ImageTag:       in.ImageTag,
		ImageDigest:    in.ImageDigest,
		MediaType:      in.ImageManifestMediaType,
	})
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     img.RegistryID,
		"repositoryName": img.RepositoryName,
		"imageId":        imageIDView(img),
	}, nil
}

func batchCheckLayerAvailability(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string   `json:"repositoryName"`
		RegistryID     string   `json:"registryId"`
		LayerDigests   []string `json:"layerDigests"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	layers, err := h.engine.BatchCheckLayerAvailability(ctx, in.RepositoryName, in.LayerDigests)
	if err != nil {
		return nil, apiErr(err)
	}
	out := make([]map[string]any, 0, len(layers))
	for _, layer := range layers {
		view := map[string]any{
			"layerDigest":       layer.LayerDigest,
			"layerAvailability": layer.LayerAvailability,
		}
		if layer.LayerSize > 0 {
			view["layerSize"] = layer.LayerSize
		}
		out = append(out, view)
	}
	return map[string]any{"layers": out}, nil
}

func getDownloadURLForLayer(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
		LayerDigest    string `json:"layerDigest"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	url, err := h.engine.GetDownloadURLForLayer(ctx, in.RepositoryName, in.LayerDigest)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"downloadUrl": url, "layerDigest": in.LayerDigest}, nil
}

func startImageScan(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string               `json:"repositoryName"`
		RegistryID     string               `json:"registryId"`
		ImageID        ecr.ImageIdentifier   `json:"imageId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	scan, err := h.engine.StartImageScan(ctx, in.RepositoryName, in.ImageID)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": scan.RepositoryName,
		"imageId":        imageIDViewOf(in.ImageID),
		"imageScanStatus": map[string]any{"status": scan.Status},
	}, nil
}

func describeImageScanFindings(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string              `json:"repositoryName"`
		RegistryID     string              `json:"registryId"`
		ImageID        ecr.ImageIdentifier  `json:"imageId"`
		NextToken      string              `json:"nextToken"`
		MaxResults     int                 `json:"maxResults"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	scan, err := h.engine.DescribeImageScanFindings(ctx, in.RepositoryName, in.ImageID)
	if err != nil {
		return nil, apiErr(err)
	}
	findings := make([]map[string]any, 0, len(scan.Findings))
	for _, f := range scan.Findings {
		findings = append(findings, map[string]any{
			"name": f.Name, "description": f.Description, "severity": f.Severity,
		})
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": scan.RepositoryName,
		"imageId":        imageIDViewOf(in.ImageID),
		"imageScanStatus": map[string]any{
			"status": scan.Status, "description": "",
		},
		"imageScanFindings": map[string]any{
			"imageScanCompletedAt": ecr.NewTime(scan.CompletedAt),
			"vulnerabilitySourceUpdatedAt": ecr.NewTime(scan.CompletedAt),
			"findingSeverityCounts":        map[string]any{},
			"findings":                    findings,
		},
	}, nil
}

// imageView renders an image detail in the ECR wire shape.
func imageView(img *ecr.Image) map[string]any {
	view := map[string]any{
		"registryId":     img.RegistryID,
		"repositoryName": img.RepositoryName,
		"imageDigest":    img.ImageDigest,
		"imageSizeInBytes": img.ImageSizeBytes,
		"imagePushedAt":  ecr.NewTime(img.ImagePushedAt),
	}
	if len(img.ImageTags) > 0 {
		view["imageTags"] = img.ImageTags
	}
	if img.LastPulledAt.IsZero() == false {
		view["lastPulledAt"] = ecr.NewTime(img.LastPulledAt)
	}
	return view
}

// imageIDView renders an image identifier in the ECR wire shape.
func imageIDView(img *ecr.Image) map[string]any {
	return imageIDViewOf(ecr.ImageIdentifier{ImageDigest: img.ImageDigest, ImageTag: img.ImageTag})
}

func imageIDViewOf(id ecr.ImageIdentifier) map[string]any {
	view := map[string]any{}
	if id.ImageDigest != "" {
		view["imageDigest"] = id.ImageDigest
	}
	if id.ImageTag != "" {
		view["imageTag"] = id.ImageTag
	}
	return view
}
