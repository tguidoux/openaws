package handlers

import (
	"bytes"
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

func init() {
	register("InitiateLayerUpload", initiateLayerUpload)
	register("UploadLayerPart", uploadLayerPart)
	register("CompleteLayerUpload", completeLayerUpload)
}

// initiateLayerUpload starts a blob upload session (the legacy ECR layer
// API; docker uses the /v2/ endpoint).
func initiateLayerUpload(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		RegistryID     string `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	uploadID, err := h.engine.InitiateLayerUpload(ctx, in.RepositoryName)
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"uploadId":       uploadID,
		"repositoryName": in.RepositoryName,
		"registryId":     h.engine.AccountID(),
	}, nil
}

// uploadLayerPart appends one chunk to an upload session. The chunk is the
// base64-encoded layerPartBlob member of the JSON body.
func uploadLayerPart(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string `json:"repositoryName"`
		UploadID       string `json:"uploadId"`
		RegistryID     string `json:"registryId"`
		PartFirstByte  int64  `json:"partFirstByte"`
		PartLastByte   int64  `json:"partLastByte"`
		LayerPartBlob  []byte `json:"layerPartBlob"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	if len(in.LayerPartBlob) == 0 {
		return nil, &APIError{Code: "InvalidParameterException", Message: "layerPartBlob is required", Status: 400}
	}
	// The engine assigns part numbers sequentially; the parts are
	// assembled in range order on completion.
	part, err := h.engine.UploadLayerPart(ctx, ecr.UploadLayerPartInput{
		Repository: in.RepositoryName, UploadID: in.UploadID, PartNumber: 1, Data: bytes.NewReader(in.LayerPartBlob),
	})
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"uploadId":       in.UploadID,
		"partNumber":     1,
		"lastModified":   ecr.NewTime(part.LastModified),
	}, nil
}

// completeLayerUpload assembles the parts and verifies the digest.
func completeLayerUpload(h *Handler, ctx context.Context, body []byte) (any, *APIError) {
	var in struct {
		RepositoryName string   `json:"repositoryName"`
		UploadID       string   `json:"uploadId"`
		LayerDigests   []string `json:"layerDigests"`
		RegistryID     string   `json:"registryId"`
	}
	if e := decode(body, &in); e != nil {
		return nil, e
	}
	digest, err := h.engine.CompleteLayerUpload(ctx, ecr.CompleteLayerUploadInput{
		Repository: in.RepositoryName, UploadID: in.UploadID, LayerDigests: in.LayerDigests,
	})
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{
		"registryId":     h.engine.AccountID(),
		"repositoryName": in.RepositoryName,
		"layerDigest":    digest,
	}, nil
}
