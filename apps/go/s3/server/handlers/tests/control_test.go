package tests

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
)

const accountHeader = "x-amz-account-id"

func controlTarget(host, arn string) string {
	return "http://" + host + "/v20180820/tags/" + url.PathEscape(arn)
}

type listTagsResult struct {
	XMLName xml.Name `xml:"ListTagsForResourceResult"`
	Tags    []struct {
		Key   string `xml:"Key"`
		Value string `xml:"Value"`
	} `xml:"Tags>Tag"`
}

func listTags(t *testing.T, h http.Handler, host, arn string) map[string]string {
	t.Helper()
	rec := do(h, http.MethodGet, controlTarget(host, arn), nil, map[string]string{accountHeader: "123456789012"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out listTagsResult
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &out))
	tags := map[string]string{}
	for _, tag := range out.Tags {
		tags[tag.Key] = tag.Value
	}
	return tags
}

func TestControlRouting(t *testing.T) {
	arn := url.PathEscape("arn:aws:s3:::photos")
	for method, want := range map[string]string{
		http.MethodGet: "ListTagsForResource", http.MethodPost: "TagResource", http.MethodDelete: "UntagResource",
	} {
		r := httptest.NewRequest(method, "http://123456789012.s3.localhost/v20180820/tags/"+arn, nil)
		r.Header.Set(accountHeader, "123456789012")
		assert.Equal(t, want, handlers.Operation(r, []string{"s3.localhost"}), method)
		bucket, key := handlers.Target(r, []string{"s3.localhost"})
		assert.Equal(t, "photos", bucket)
		assert.Empty(t, key)
	}
	// Without x-amz-account-id it is a plain S3 request on bucket "v20180820".
	r := httptest.NewRequest(http.MethodGet, "/v20180820/tags/"+arn, nil)
	assert.Equal(t, "GetObject", handlers.Operation(r, nil))
}

func TestControlTaggingSharedWithBucketTagging(t *testing.T) {
	h, e := newHandler(handlers.Options{BaseDomains: []string{"s3.localhost"}})
	_, err := e.CreateBucket(context.Background(), "photos", "")
	require.NoError(t, err)
	// The SDK sends S3 Control requests to <account>.<endpoint host>: it must
	// not be read as a virtual-hosted bucket.
	host := "123456789012.s3.localhost:9410"
	hdr := map[string]string{accountHeader: "123456789012"}

	assert.Empty(t, listTags(t, h, host, "arn:aws:s3:::photos"))

	body := `<TagResourceRequest xmlns="http://awss3control.amazonaws.com/doc/2018-08-20/"><Tags>` +
		`<Tag><Key>env</Key><Value>dev</Value></Tag><Tag><Key>team</Key><Value>core</Value></Tag></Tags></TagResourceRequest>`
	rec := do(h, http.MethodPost, controlTarget(host, "arn:aws:s3:::photos"), strings.NewReader(body), hdr)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	// Same tags through GetBucketTagging.
	rec = do(h, http.MethodGet, "/photos?tagging", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Key>env</Key><Value>dev</Value>")
	assert.Contains(t, rec.Body.String(), "<Key>team</Key><Value>core</Value>")

	// TagResource merges; the regional bucket ARN form works too.
	regional := "arn:aws:s3:us-east-1:123456789012:bucket/photos"
	body = `<TagResourceRequest><Tags><Tag><Key>env</Key><Value>prod</Value></Tag></Tags></TagResourceRequest>`
	rec = do(h, http.MethodPost, controlTarget(host, regional), strings.NewReader(body), hdr)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]string{"env": "prod", "team": "core"}, listTags(t, h, "localhost", regional))

	rec = do(h, http.MethodDelete, controlTarget(host, "arn:aws:s3:::photos")+"?tagKeys=env&tagKeys=missing", nil, hdr)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]string{"team": "core"}, listTags(t, h, host, "arn:aws:s3:::photos"))

	// PutBucketTagging replaces what ListTagsForResource sees.
	rec = do(h, http.MethodPut, "/photos?tagging", strings.NewReader(`<Tagging><TagSet><Tag><Key>a</Key><Value>b</Value></Tag></TagSet></Tagging>`), nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]string{"a": "b"}, listTags(t, h, host, "arn:aws:s3:::photos"))

	rec = do(h, http.MethodDelete, controlTarget(host, "arn:aws:s3:::photos")+"?tagKeys=a", nil, hdr)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = do(h, http.MethodGet, "/photos?tagging", nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "NoSuchTagSet")
}

func TestControlErrors(t *testing.T) {
	h, e := newHandler(handlers.Options{})
	_, err := e.CreateBucket(context.Background(), "photos", "")
	require.NoError(t, err)
	hdr := map[string]string{accountHeader: "123456789012"}

	rec := do(h, http.MethodGet, controlTarget("localhost", "arn:aws:s3:::missing"), nil, hdr)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	var body struct {
		XMLName   xml.Name `xml:"ErrorResponse"`
		Code      string   `xml:"Error>Code"`
		Message   string   `xml:"Error>Message"`
		RequestID string   `xml:"RequestId"`
	}
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Equal(t, "NoSuchBucket", body.Code)
	assert.NotEmpty(t, body.RequestID)

	rec = do(h, http.MethodGet, controlTarget("localhost", "arn:aws:s3:::photos/key"), nil, hdr)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>InvalidRequest</Code>")

	rec = do(h, http.MethodPost, controlTarget("localhost", "arn:aws:s3:::photos"),
		strings.NewReader(`<TagResourceRequest><Tags><Tag><Key>aws:x</Key><Value>1</Value></Tag></Tags></TagResourceRequest>`), hdr)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>InvalidTag</Code>")

	rec = do(h, http.MethodPut, controlTarget("localhost", "arn:aws:s3:::photos"), nil, hdr)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = do(h, http.MethodGet, "http://localhost/v20180820/jobs", nil, hdr)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
	assert.Contains(t, rec.Body.String(), "<ErrorResponse>")
}

func TestCreateBucketConfigurationTags(t *testing.T) {
	h, e := newHandler(handlers.Options{})
	body := `<CreateBucketConfiguration><Tags><Tag><Key>env</Key><Value>dev</Value></Tag></Tags></CreateBucketConfiguration>`
	rec := do(h, http.MethodPut, "/tagged", strings.NewReader(body), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	b, err := e.GetBucket(context.Background(), "tagged")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, b.Tags)
}
