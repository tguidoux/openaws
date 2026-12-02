package tests

import (
	"io"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

type api struct {
	t *testing.T
	h http.Handler
}

func newAPI(t *testing.T) *api {
	t.Helper()
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: "us-east-1", AccountID: "123456789012",
		Secret: []byte("test-secret"), NodeAddress: "localhost:9400",
		Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	return &api{t: t, h: handlers.NewHandler(engine, logger.New("test", logger.UncontextualLoggerType), handlers.Options{})}
}

func (a *api) do(method, path string, body any, headers ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
		reader = nil
	case string:
		reader = strings.NewReader(b)
	case io.Reader:
		reader = b
	default:
		data, err := json.Marshal(b)
		require.NoError(a.t, err)
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func (a *api) action(action string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	return a.do(http.MethodPost, "/", body,
		handlers.TargetHeader, handlers.TargetPrefix+action,
		"Content-Type", handlers.JSONContentType)
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

func TestActionDispatch(t *testing.T) {
	a := newAPI(t)

	// Unknown action.
	rec := a.action("NoSuchAction", "{}")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	body := decode(t, rec)
	assert.Equal(t, "UnknownOperationException", body["__type"])

	// Missing target header.
	rec = a.do(http.MethodPost, "/", "{}")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Wrong method.
	rec = a.do(http.MethodGet, "/", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestCreateAndDescribeRepositories(t *testing.T) {
	a := newAPI(t)

	rec := a.action("CreateRepository", map[string]any{
		"repositoryName": "my-app",
		"imageScanningConfiguration": map[string]any{"scanOnPush": true},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	repo := body["repository"].(map[string]any)
	assert.Equal(t, "my-app", repo["repositoryName"])
	assert.Equal(t, "arn:aws:ecr:us-east-1:123456789012:repository/my-app", repo["repositoryArn"])
	assert.Equal(t, "localhost:9400/my-app", repo["repositoryUri"])
	assert.Equal(t, true, repo["imageScanningConfiguration"].(map[string]any)["scanOnPush"])

	// Duplicate.
	rec = a.action("CreateRepository", map[string]any{"repositoryName": "my-app"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, ecr.CodeRepositoryNameExists, rec.Header().Get("X-Amz-ErrorType"))

	// Describe.
	rec = a.action("DescribeRepositories", map[string]any{})
	require.Equal(t, http.StatusOK, rec.Code)
	body = decode(t, rec)
	repos := body["repositories"].([]any)
	require.Len(t, repos, 1)
	described := repos[0].(map[string]any)
	assert.Equal(t, map[string]any{"scanOnPush": true}, described["imageScanningConfiguration"])
	assert.Equal(t, map[string]any{"encryptionType": "AES256"}, described["encryptionConfiguration"])

	// Unset configurations are still returned, like AWS.
	rec = a.action("CreateRepository", map[string]any{"repositoryName": "plain"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	plain := decode(t, rec)["repository"].(map[string]any)
	assert.Equal(t, map[string]any{"scanOnPush": false}, plain["imageScanningConfiguration"])
}

func TestPutImageAndListImages(t *testing.T) {
	a := newAPI(t)
	a.action("CreateRepository", map[string]any{"repositoryName": "app"})

	manifest := `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:` + strings.Repeat("a", 64) + `","size":7},"layers":[]}`
	rec := a.action("PutImage", map[string]any{
		"repositoryName": "app", "imageManifest": manifest, "imageTag": "v1",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = a.action("ListImages", map[string]any{"repositoryName": "app"})
	require.Equal(t, http.StatusOK, rec.Code)
	body := decode(t, rec)
	ids := body["imageIds"].([]any)
	require.Len(t, ids, 2)

	rec = a.action("DescribeImages", map[string]any{"repositoryName": "app"})
	require.Equal(t, http.StatusOK, rec.Code)
	body = decode(t, rec)
	details := body["imageDetails"].([]any)
	require.Len(t, details, 1)
	detail := details[0].(map[string]any)
	assert.Equal(t, []any{"v1"}, detail["imageTags"])

	// BatchGetImage.
	rec = a.action("BatchGetImage", map[string]any{
		"repositoryName": "app", "imageIds": []map[string]any{{"imageTag": "v1"}},
	})
	require.Equal(t, http.StatusOK, rec.Code)
	body = decode(t, rec)
	images := body["images"].([]any)
	require.Len(t, images, 1)
	assert.Contains(t, images[0].(map[string]any)["imageManifest"], "schemaVersion")
}

func TestGetAuthorizationToken(t *testing.T) {
	a := newAPI(t)

	rec := a.action("GetAuthorizationToken", map[string]any{})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	authData := body["authorizationData"].([]any)
	require.Len(t, authData, 1)
	token := authData[0].(map[string]any)["authorizationToken"].(string)
	assert.NotEmpty(t, token)

	// The token decodes to AWS:<value>.
	raw, err := base64.StdEncoding.DecodeString(token)
	require.NoError(t, err)
	user, _, _ := strings.Cut(string(raw), ":")
	assert.Equal(t, "AWS", user)
}

func TestRegistryEndpoint(t *testing.T) {
	a := newAPI(t)

	// Unauthenticated /v2/ is a 401.
	rec := a.do(http.MethodGet, "/v2/", nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// Get a token and use it as the docker login password.
	tokenRec := a.action("GetAuthorizationToken", map[string]any{})
	body := decode(t, tokenRec)
	token := body["authorizationData"].([]any)[0].(map[string]any)["authorizationToken"].(string)
	raw, err := base64.StdEncoding.DecodeString(token)
	require.NoError(t, err)
	_, tokenValue, _ := strings.Cut(string(raw), ":")

	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("AWS:"+tokenValue))
	rec = a.do(http.MethodGet, "/v2/", nil, "Authorization", auth)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "registry/2.0", rec.Header().Get("Docker-Distribution-API-Version"))

	// Push flow: create the repository, upload a blob monolithically, then
	// the manifest.
	a.action("CreateRepository", map[string]any{"repositoryName": "app"})
	layer := []byte("layer content")
	layerDigest := blob.Digest(layer)
	rec = a.do(http.MethodPost, "/v2/app/blobs/uploads/?digest="+layerDigest,
		bytes.NewReader(layer), "Authorization", auth)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:%s","size":7},"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"%s","size":%d}]}`,
		strings.Repeat("b", 64), layerDigest, len(layer))
	rec = a.do(http.MethodPut, "/v2/app/manifests/v1", manifest, "Authorization", auth,
		"Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Pull the manifest back.
	rec = a.do(http.MethodGet, "/v2/app/manifests/v1", nil, "Authorization", auth)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, manifest, rec.Body.String())

	// Pull the blob back.
	rec = a.do(http.MethodGet, "/v2/app/blobs/"+layerDigest, nil, "Authorization", auth)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, layer, rec.Body.Bytes())

	// Tags list.
	rec = a.do(http.MethodGet, "/v2/app/tags/list", nil, "Authorization", auth)
	require.Equal(t, http.StatusOK, rec.Code)
	tagsBody := decode(t, rec)
	assert.Equal(t, []any{"v1"}, tagsBody["tags"])

	// Catalog.
	rec = a.do(http.MethodGet, "/v2/_catalog", nil, "Authorization", auth)
	require.Equal(t, http.StatusOK, rec.Code)
	catalogBody := decode(t, rec)
	assert.Equal(t, []any{"app"}, catalogBody["repositories"])

	// A blob referenced by an image is shared: it cannot be deleted.
	rec = a.do(http.MethodDelete, "/v2/app/blobs/"+layerDigest, nil, "Authorization", auth)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, rec.Body.String())
	rec = a.do(http.MethodGet, "/v2/app/blobs/"+layerDigest, nil, "Authorization", auth)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestRegistryRejectsTraversalDigests(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "a", "b", "blobs")
	outside := filepath.Join(parent, "outside")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	store, err := blob.NewFilesystem(root)
	require.NoError(t, err)
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: "us-east-1", AccountID: "123456789012",
		Secret: []byte("test-secret"), NodeAddress: "localhost:9400",
		Blobs: store,
	})
	require.NoError(t, err)
	a := &api{t: t, h: handlers.NewHandler(engine, logger.New("test", logger.UncontextualLoggerType), handlers.Options{})}

	tokenRec := a.action("GetAuthorizationToken", map[string]any{})
	token := decode(t, tokenRec)["authorizationData"].([]any)[0].(map[string]any)["authorizationToken"].(string)
	raw, err := base64.StdEncoding.DecodeString(token)
	require.NoError(t, err)
	auth := "Basic " + base64.StdEncoding.EncodeToString(raw)
	a.action("CreateRepository", map[string]any{"repositoryName": "app"})

	evil := "sha256:..%2F..%2F..%2Foutside"
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodDelete} {
		rec := a.do(method, "/v2/app/blobs/"+evil, nil, "Authorization", auth)
		assert.Equal(t, http.StatusBadRequest, rec.Code, method)
		if method != http.MethodHead {
			assert.Contains(t, rec.Body.String(), "DIGEST_INVALID", method)
		}
	}
	rec := a.do(http.MethodPost, "/v2/app/blobs/uploads/?mount="+evil+"&from=other", nil, "Authorization", auth)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = a.do(http.MethodPost, "/v2/app/blobs/uploads/?digest="+evil, "x", "Authorization", auth)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = a.do(http.MethodPost, "/v2/app/blobs/uploads/", nil, "Authorization", auth)
	require.Equal(t, http.StatusAccepted, rec.Code)
	rec = a.do(http.MethodPut, rec.Header().Get("Location")+"?digest="+evil, "x", "Authorization", auth)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = a.action("BatchCheckLayerAvailability", map[string]any{
		"repositoryName": "app", "layerDigests": []string{"sha256:../../../outside"},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = a.action("GetDownloadUrlForLayer", map[string]any{
		"repositoryName": "app", "layerDigest": "sha256:../../../outside",
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	data, err := os.ReadFile(outside)
	require.NoError(t, err, "a file outside the blob root must never be removed")
	assert.Equal(t, "secret", string(data))
}

func TestLifecyclePolicyActions(t *testing.T) {
	a := newAPI(t)
	a.action("CreateRepository", map[string]any{"repositoryName": "app"})

	policy := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`
	rec := a.action("PutLifecyclePolicy", map[string]any{
		"repositoryName": "app", "lifecyclePolicyText": policy,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = a.action("GetLifecyclePolicy", map[string]any{"repositoryName": "app"})
	require.Equal(t, http.StatusOK, rec.Code)
	body := decode(t, rec)
	assert.Equal(t, policy, body["lifecyclePolicyText"])

	rec = a.action("DeleteLifecyclePolicy", map[string]any{"repositoryName": "app"})
	require.Equal(t, http.StatusOK, rec.Code)

	rec = a.action("GetLifecyclePolicy", map[string]any{"repositoryName": "app"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, ecr.CodeLifecycleNotFound, rec.Header().Get("X-Amz-ErrorType"))
}
