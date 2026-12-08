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
	// A page holds 100 objects by default.
	body := get(h, "/buckets/ui-bucket?prefix="+url.QueryEscape("p q/")).Body.String()
	text := html.UnescapeString(body)
	assert.True(t, strings.Contains(text, ">k+0099<"), "first page ends at k+0099")
	assert.False(t, strings.Contains(text, ">k+0100<"), "first page lists beyond the page size")

	next := link(t, body, `href="([^"]*)">Next page`)
	assert.Equal(t, "/buckets/ui-bucket", next.Path)
	assert.Equal(t, "p q/", next.Query().Get("prefix"))
	assert.Equal(t, "p q/k+0099", next.Query().Get("after"), "the next page starts after the last key shown")

	text = html.UnescapeString(get(h, next.String()).Body.String())
	assert.True(t, strings.Contains(text, ">k+0100<"), "next page misses k+0100")
	assert.False(t, strings.Contains(text, ">k+0099<"), "next page repeats k+0099")

	// The page size is a choice; it is kept across pages.
	body = get(h, "/buckets/ui-bucket?prefix="+url.QueryEscape("p q/")+"&pageSize=250").Body.String()
	text = html.UnescapeString(body)
	assert.True(t, strings.Contains(text, ">k+0249<"), "a 250-object page ends at k+0249")
	assert.False(t, strings.Contains(text, ">k+0250<"), "a 250-object page lists beyond its size")
	next = link(t, body, `href="([^"]*)">Next page`)
	assert.Equal(t, "250", next.Query().Get("pageSize"), "the page size is kept on the next page")
	assert.Contains(t, body, `<option value="250" selected>`, "the chosen page size is the selected option")
}

// TestPreviousPageLink checks that the previous page returns to where the
// current one started.
func TestPreviousPageLink(t *testing.T) {
	h, e := newUI(t)
	_, err := e.CreateBucket(context.Background(), "ui-bucket", "")
	require.NoError(t, err)
	for i := range 300 {
		putObject(t, e, "ui-bucket", fmt.Sprintf("k%04d", i))
	}
	first := get(h, "/buckets/ui-bucket").Body.String()
	assert.False(t, strings.Contains(first, ">Previous<"), "the first page has no previous page")

	second := link(t, first, `href="([^"]*)">Next page`)
	body := get(h, second.String()).Body.String()
	assert.Contains(t, body, ">Previous<", "the second page links back")
	prev := link(t, body, `href="([^"]*)">Previous`)
	assert.Equal(t, "/buckets/ui-bucket", prev.Path)
	assert.Empty(t, prev.Query().Get("after"), "the previous page of the second page is the first page")
	assert.True(t, strings.Contains(html.UnescapeString(get(h, prev.String()).Body.String()), ">k0000<"))
}

// postForm posts a form to the UI the way the browser does.
func postForm(h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// keysIn lists the object keys of a bucket.
func keysIn(t *testing.T, e *s3.Engine, bucket string) []string {
	t.Helper()
	out, err := e.ListObjects(context.Background(), &s3.ListObjectsInput{Bucket: bucket})
	require.NoError(t, err)
	keys := make([]string, len(out.Objects))
	for i, o := range out.Objects {
		keys[i] = o.Key
	}
	return keys
}

// TestBulkDeleteObjects selects objects and a folder on a bucket page and
// deletes them in one request: the objects go, every object inside the
// selected folder goes, and the browser returns to the folder it listed.
func TestBulkDeleteObjects(t *testing.T) {
	h, e := newUI(t)
	_, err := e.CreateBucket(context.Background(), "bulk-bucket", "")
	require.NoError(t, err)
	for _, key := range []string{"keep.txt", "remove-1.txt", "remove-2.txt", "logs/day-1.txt", "logs/day-2.txt", "logs/day-3.txt", "other/file.txt"} {
		putObject(t, e, "bulk-bucket", key)
	}

	// The page offers a checkbox for every object and folder.
	body := get(h, "/buckets/bulk-bucket").Body.String()
	assert.Contains(t, body, `action="/buckets/bulk-bucket/objects/bulk" data-bulk`)
	assert.Contains(t, body, `name="ids" value="logs/"`, "folders can be selected")
	assert.Contains(t, body, `name="ids" value="remove-1.txt"`)

	// Nothing selected is rejected.
	rec := postForm(h, "/buckets/bulk-bucket/objects/bulk", url.Values{"action": {"delete"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=select+at+least+one+row")

	// Two objects and the whole logs folder.
	rec = postForm(h, "/buckets/bulk-bucket/objects/bulk", url.Values{
		"action": {"delete"}, "ids": {"remove-1.txt", "remove-2.txt", "logs/"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "5 objects deleted", loc.Query().Get("success"), "2 objects and the 3 inside logs/")
	assert.Equal(t, "/buckets/bulk-bucket", loc.Path)

	assert.Equal(t, []string{"keep.txt", "other/file.txt"}, keysIn(t, e, "bulk-bucket"))
}

// TestBulkDeleteInsideFolder checks a selection made inside a folder: only
// keys relative to that folder are offered, and the browser returns there.
func TestBulkDeleteInsideFolder(t *testing.T) {
	h, e := newUI(t)
	_, err := e.CreateBucket(context.Background(), "nested-bucket", "")
	require.NoError(t, err)
	for _, key := range []string{"docs/a.txt", "docs/b.txt", "docs/sub/c.txt", "top.txt"} {
		putObject(t, e, "nested-bucket", key)
	}

	rec := postForm(h, "/buckets/nested-bucket/objects/bulk", url.Values{
		"action": {"delete"}, "prefix": {"docs/"}, "ids": {"docs/a.txt", "docs/sub/"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "/buckets/nested-bucket", loc.Path)
	assert.Equal(t, "docs/", loc.Query().Get("prefix"), "the browser returns to the folder")
	assert.Equal(t, "2 objects deleted", loc.Query().Get("success"))

	assert.Equal(t, []string{"docs/b.txt", "top.txt"}, keysIn(t, e, "nested-bucket"))
}

// TestPageSizeSnapsToOfferedChoices checks that a page size from the URL is
// one of the sizes the page offers, so the control shows the size in use.
func TestPageSizeSnapsToOfferedChoices(t *testing.T) {
	h, e := newUI(t)
	_, err := e.CreateBucket(context.Background(), "sizes-bucket", "")
	require.NoError(t, err)
	for i := range 300 {
		putObject(t, e, "sizes-bucket", fmt.Sprintf("k%03d", i))
	}
	for _, tc := range []struct {
		asked string
		shown int
		rows  int
	}{
		{"", 100, 100}, {"10", 25, 25}, {"25", 25, 25}, {"120", 100, 100}, {"130", 100, 100}, {"180", 250, 250}, {"99999", 1000, 300}, {"abc", 100, 100},
	} {
		path := "/buckets/sizes-bucket"
		if tc.asked != "" {
			path += "?pageSize=" + tc.asked
		}
		body := get(h, path).Body.String()
		assert.Contains(t, body, fmt.Sprintf(`<option value="%d" selected>`, tc.shown), "pageSize=%q", tc.asked)
		assert.Equal(t, tc.rows, strings.Count(body, `name="ids" value="k`), "rows for pageSize=%q", tc.asked)
	}
}
