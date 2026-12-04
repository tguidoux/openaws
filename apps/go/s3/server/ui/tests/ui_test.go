package tests

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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

// TestPublicBucketPolicyDoesNotOpenUI checks that anonymous access (public
// bucket policies) only concerns the S3 API: UI pages and downloads of a
// public bucket still require a sign-in.
func TestPublicBucketPolicyDoesNotOpenUI(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	e := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	_, err := e.CreateBucket(context.Background(), "public", "")
	require.NoError(t, err)
	require.NoError(t, e.PutBucketPolicy(context.Background(), "public", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Principal":"*","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::public","arn:aws:s3:::public/*"]}]}`))
	_, err = e.PutObject(context.Background(), &s3.PutObjectInput{Bucket: "public", Key: "index.html", Body: strings.NewReader("hi")})
	require.NoError(t, err)
	creds := credentials.NewMemoryCredentialStore()
	srv := ui.NewServer(0, e, creds, "http://localhost:9410", "us-east-1", "123456789012", true, log)
	srv.SetAuth(sharedui.Auth{Service: "s3", Title: "OpenS3", Authenticate: sharedui.CredentialStoreAuthenticator(creds)})
	h := srv.Handler()

	for _, path := range []string{"/", "/buckets/public", "/buckets/public/download?key=index.html"} {
		rec := get(h, path)
		assert.Equal(t, http.StatusSeeOther, rec.Code, path)
		assert.Contains(t, rec.Header().Get("Location"), "/login", path)
	}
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

func putObject(t *testing.T, e *s3.Engine, bucket, key string) {
	t.Helper()
	_, err := e.PutObject(context.Background(), &s3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader("x")})
	require.NoError(t, err)
}

// links returns the HTML-decoded URLs of the attributes matched by pattern
// (one capture group), as a browser would follow them.
func links(body, pattern string) []string {
	var out []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(body, -1) {
		out = append(out, html.UnescapeString(m[1]))
	}
	return out
}

func link(t *testing.T, body, pattern string) *url.URL {
	t.Helper()
	all := links(body, pattern)
	require.Len(t, all, 1, pattern)
	u, err := url.Parse(all[0])
	require.NoError(t, err)
	return u
}

// TestFolderLinksEncodeOnce follows the folder links of the bucket page: the
// prefix must be query-escaped once, so the folder lists its objects (#63).
func TestFolderLinksEncodeOnce(t *testing.T) {
	h, e := newUI(t)
	_, err := e.CreateBucket(context.Background(), "ui-bucket", "")
	require.NoError(t, err)
	for _, key := range []string{"a/b.txt", "my dir/c d.txt", "x+y/e+f.txt"} {
		putObject(t, e, "ui-bucket", key)
	}
	root := get(h, "/buckets/ui-bucket").Body.String()

	folders := map[string]string{}
	for _, href := range links(root, `<a href="([^"]*)" class="s3-folder"`) {
		u, err := url.Parse(href)
		require.NoError(t, err)
		assert.Equal(t, "/buckets/ui-bucket", u.Path, href)
		folders[u.Query().Get("prefix")] = href
	}
	want := map[string]string{"a/": "b.txt", "my dir/": "c d.txt", "x+y/": "e+f.txt"}
	require.Len(t, folders, len(want))

	for folder, name := range want {
		href, ok := folders[folder]
		require.True(t, ok, "no folder link for %q in %v", folder, folders)
		rec := get(h, href)
		require.Equal(t, http.StatusOK, rec.Code, href)
		body := rec.Body.String()
		text := html.UnescapeString(body)
		assert.False(t, strings.Contains(text, "No objects"), "%s: folder is empty", href)
		assert.True(t, strings.Contains(text, ">"+name+"</a>"), "%s: %q not listed", href, name)

		upload := link(t, body, `action="(/buckets/ui-bucket/upload[^"]*)"`)
		assert.Equal(t, folder, upload.Query().Get("prefix"))

		obj := link(t, body, `href="(/buckets/ui-bucket/object[^"]*)"`)
		assert.Equal(t, folder+name, obj.Query().Get("key"))
		objPage := get(h, obj.String())
		require.Equal(t, http.StatusOK, objPage.Code, obj.String())
		dl := link(t, objPage.Body.String(), `href="(/buckets/ui-bucket/download[^"]*)"`)
		assert.Equal(t, "x", get(h, dl.String()).Body.String())
	}
}

// TestNextPageLink checks the Next page link of a truncated listing keeps the
// prefix and continuation marker intact.
func TestNextPageLink(t *testing.T) {
	h, e := newUI(t)
	_, err := e.CreateBucket(context.Background(), "ui-bucket", "")
	require.NoError(t, err)
	for i := 0; i <= 1000; i++ {
		putObject(t, e, "ui-bucket", fmt.Sprintf("p q/k+%04d", i))
	}
	body := get(h, "/buckets/ui-bucket?prefix="+url.QueryEscape("p q/")).Body.String()
	assert.False(t, strings.Contains(html.UnescapeString(body), ">k+1000<"), "first page lists k+1000")

	next := link(t, body, `href="([^"]*)">Next page`)
	assert.Equal(t, "/buckets/ui-bucket", next.Path)
	assert.Equal(t, "p q/", next.Query().Get("prefix"))
	assert.Equal(t, "p q/k+0999", next.Query().Get("after"))

	text := html.UnescapeString(get(h, next.String()).Body.String())
	assert.True(t, strings.Contains(text, ">k+1000<"), "next page misses k+1000")
	assert.False(t, strings.Contains(text, ">k+0999<"), "next page repeats k+0999")
}
