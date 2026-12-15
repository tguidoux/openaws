package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/ecr/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type fixture struct {
	srv    http.Handler
	engine *ecr.Engine
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType)
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: "us-east-1", AccountID: "123456789012",
		Secret: []byte("s"), NodeAddress: "localhost:9400", Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9400", "us-east-1", "123456789012", true, log))
	return &fixture{srv: srv.Handler(), engine: engine}
}

func (f *fixture) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func (f *fixture) post(t *testing.T, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func TestIndexPage(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "OpenECR")
	assert.Contains(t, rec.Body.String(), "No repositories yet")
}

func TestCreateAndRepoPage(t *testing.T) {
	f := newFixture(t)

	rec := f.post(t, "/repos", url.Values{"name": {"my-app"}, "imageTagMutability": {"MUTABLE"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "/repos/my-app")

	rec = f.get(t, "/repos/my-app")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "my-app")
	assert.Contains(t, body, "localhost:9400/my-app")
	assert.Contains(t, body, "docker push")

	// Duplicate creation shows the error.
	rec = f.post(t, "/repos", url.Values{"name": {"my-app"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=")
}

func TestImagePage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.engine.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)
	manifest := `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:` + strings.Repeat("a", 64) + `","size":7},"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"sha256:` + strings.Repeat("b", 64) + `","size":100}]}`
	img, err := f.engine.PutImage(ctx, ecr.PutImageInput{RepositoryName: "app", ImageManifest: manifest, ImageTag: "v1"})
	require.NoError(t, err)

	rec := f.get(t, "/repos/app/images/"+img.ImageDigest)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "Layers")
	assert.Contains(t, body, "v1")
	assert.Contains(t, body, "schemaVersion")
}

func TestLifecyclePage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.engine.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)

	rec := f.get(t, "/repos/app/lifecycle")
	require.Equal(t, http.StatusOK, rec.Code)

	policy := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`
	rec = f.post(t, "/repos/app/lifecycle", url.Values{"policy": {policy}})
	require.Equal(t, http.StatusSeeOther, rec.Code)

	rec = f.get(t, "/repos/app/lifecycle")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "imageCountMoreThan")
}

func TestPullThroughAndRegistryPages(t *testing.T) {
	f := newFixture(t)

	rec := f.get(t, "/pullthrough")
	require.Equal(t, http.StatusOK, rec.Code)

	rec = f.post(t, "/pullthrough", url.Values{"prefix": {"docker-hub"}, "upstream": {"https://registry-1.docker.io"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)

	rec = f.get(t, "/pullthrough")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "docker-hub")

	rec = f.get(t, "/registry")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Registry policy")
}

func TestBulkPullThroughDeletesSelectedRules(t *testing.T) {
	f := newFixture(t)
	for _, prefix := range []string{"docker-hub", "ghcr", "quay"} {
		rec := f.post(t, "/pullthrough", url.Values{"prefix": {prefix}, "upstream": {"https://upstream.example.com"}})
		require.Equal(t, http.StatusSeeOther, rec.Code)
	}

	rec := f.get(t, "/pullthrough")
	assert.Contains(t, rec.Body.String(), `action="/pullthrough-bulk"`, "the list offers bulk actions")

	rec = f.post(t, "/pullthrough-bulk", url.Values{"action": {"delete"}, "ids": {"docker-hub", "quay"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "2+rules+deleted")

	body := f.get(t, "/pullthrough").Body.String()
	assert.NotContains(t, body, `value="docker-hub" data-select-row`, "the selected rules are gone")
	assert.NotContains(t, body, `value="quay" data-select-row`)
	assert.Contains(t, body, `value="ghcr" data-select-row`, "an unselected rule is kept")
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}

// TestTerraformPage checks that the Terraform tab points the provider at this
// server and shows examples/ecr/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	rec := newFixture(t).get(t, "/terraform")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `ecr = &#34;http://localhost:9400&#34;`)
	assert.Contains(t, body, `aws_ecr_lifecycle_policy`)
}

func TestRepoPageShowsNeverForAnImageNeverPulled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.engine.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)
	manifest := `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:` + strings.Repeat("a", 64) + `","size":7},"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"sha256:` + strings.Repeat("b", 64) + `","size":100}]}`
	_, err = f.engine.PutImage(ctx, ecr.PutImageInput{RepositoryName: "app", ImageManifest: manifest, ImageTag: "v1"})
	require.NoError(t, err)

	rec := f.get(t, "/repos/app")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "Never", "an image never pulled shows Never")
	assert.NotContains(t, body, "0001-01-01", "a missing timestamp never shows as the year 1")
}
