package tests

import (
	"bytes"
	"context"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/s3/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func newUI(t *testing.T) (http.Handler, *s3.Engine) {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	e := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	srv := openUI(ui.NewServer(0, e, credentials.NewMemoryCredentialStore(), "http://localhost:9410", "us-east-1", "123456789012", true, log))
	return srv.Handler(), e
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestPagesRender(t *testing.T) {
	h, _ := newUI(t)
	for path, want := range map[string]string{"/": "Buckets", "/credentials": "Credentials", "/metrics": "Metrics"} {
		rec := get(h, path)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}

func TestBucketBrowserFlow(t *testing.T) {
	h, e := newUI(t)
	form := strings.NewReader("name=ui-bucket&versioning=on")
	req := httptest.NewRequest(http.MethodPost, "/buckets", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "notes.txt")
	_, _ = fw.Write([]byte("hello ui"))
	mw.Close()
	req = httptest.NewRequest(http.MethodPost, "/buckets/ui-bucket/upload?prefix=docs/", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "Uploaded")

	obj, err := e.HeadObject(context.Background(), "ui-bucket", "docs/notes.txt", "")
	require.NoError(t, err)
	assert.Equal(t, "text/plain; charset=utf-8", obj.Meta.ContentType)

	assert.Contains(t, get(h, "/buckets/ui-bucket").Body.String(), "docs/")
	assert.Contains(t, get(h, "/buckets/ui-bucket?prefix=docs/").Body.String(), "notes.txt")
	assert.Contains(t, get(h, "/buckets/ui-bucket/object?key=docs/notes.txt").Body.String(), obj.ETag)
	dl := get(h, "/buckets/ui-bucket/download?key=docs/notes.txt")
	assert.Equal(t, "hello ui", dl.Body.String())
	assert.Contains(t, dl.Header().Get("Content-Disposition"), "notes.txt")

	assert.Equal(t, http.StatusNotFound, get(h, "/buckets/missing-bucket").Code)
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
// server and shows examples/s3/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	h, _ := newUI(t)
	rec := get(h, "/terraform")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `s3 = &#34;http://localhost:9410&#34;`)
	assert.Contains(t, body, `s3control = &#34;http://localhost:9410&#34;`)
	assert.Contains(t, body, `aws_s3_bucket_versioning`)
	assert.Contains(t, body, `S3 Control`)
}
