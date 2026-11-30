package integration

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func apiCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

func testObjectRoundTrip(t *testing.T, tls bool) {
	srv := NewServer(t, tls)
	c := srv.S3
	_, err := c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("sdk-bucket")})
	require.NoError(t, err)
	_, err = c.HeadBucket(bg, &awss3.HeadBucketInput{Bucket: aws.String("sdk-bucket")})
	require.NoError(t, err)

	put, err := c.PutObject(bg, &awss3.PutObjectInput{
		Bucket: aws.String("sdk-bucket"), Key: aws.String("dir/hello world.txt"),
		Body: strings.NewReader("hello, s3"), ContentType: aws.String("text/plain"),
		Metadata: map[string]string{"owner": "tests"}, Tagging: aws.String("env=test&team=a%20b"),
		ChecksumAlgorithm: types.ChecksumAlgorithmCrc32c,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(put.ETag))
	assert.NotEmpty(t, aws.ToString(put.ChecksumCRC32C))

	get, err := c.GetObject(bg, &awss3.GetObjectInput{Bucket: aws.String("sdk-bucket"), Key: aws.String("dir/hello world.txt"), ChecksumMode: types.ChecksumModeEnabled})
	require.NoError(t, err)
	body, _ := io.ReadAll(get.Body)
	get.Body.Close()
	assert.Equal(t, "hello, s3", string(body))
	assert.Equal(t, "text/plain", aws.ToString(get.ContentType))
	assert.Equal(t, "tests", get.Metadata["owner"])
	assert.Equal(t, aws.Int32(2), get.TagCount)

	rng, err := c.GetObject(bg, &awss3.GetObjectInput{Bucket: aws.String("sdk-bucket"), Key: aws.String("dir/hello world.txt"), Range: aws.String("bytes=7-")})
	require.NoError(t, err)
	body, _ = io.ReadAll(rng.Body)
	assert.Equal(t, "s3", string(body))
	assert.Equal(t, "bytes 7-8/9", aws.ToString(rng.ContentRange))

	tags, err := c.GetObjectTagging(bg, &awss3.GetObjectTaggingInput{Bucket: aws.String("sdk-bucket"), Key: aws.String("dir/hello world.txt")})
	require.NoError(t, err)
	require.Len(t, tags.TagSet, 2)
	assert.Equal(t, "a b", aws.ToString(tags.TagSet[1].Value))

	_, err = c.GetObject(bg, &awss3.GetObjectInput{Bucket: aws.String("sdk-bucket"), Key: aws.String("missing")})
	var nsk *types.NoSuchKey
	assert.ErrorAs(t, err, &nsk)

	_, err = c.HeadObject(bg, &awss3.HeadObjectInput{Bucket: aws.String("sdk-bucket"), Key: aws.String("dir/hello world.txt"), IfNoneMatch: put.ETag})
	assert.Error(t, err)

	list, err := c.ListObjectsV2(bg, &awss3.ListObjectsV2Input{Bucket: aws.String("sdk-bucket"), Delimiter: aws.String("/")})
	require.NoError(t, err)
	require.Len(t, list.CommonPrefixes, 1)
	assert.Equal(t, "dir/", aws.ToString(list.CommonPrefixes[0].Prefix))

	_, err = c.CopyObject(bg, &awss3.CopyObjectInput{Bucket: aws.String("sdk-bucket"), Key: aws.String("copy.txt"),
		CopySource: aws.String("sdk-bucket/dir/hello%20world.txt")})
	require.NoError(t, err)

	del, err := c.DeleteObjects(bg, &awss3.DeleteObjectsInput{Bucket: aws.String("sdk-bucket"), Delete: &types.Delete{
		Objects: []types.ObjectIdentifier{{Key: aws.String("copy.txt")}, {Key: aws.String("dir/hello world.txt")}},
	}})
	require.NoError(t, err)
	assert.Len(t, del.Deleted, 2)

	_, err = c.DeleteBucket(bg, &awss3.DeleteBucketInput{Bucket: aws.String("sdk-bucket")})
	require.NoError(t, err)
}

func TestObjectRoundTripHTTP(t *testing.T)  { testObjectRoundTrip(t, false) }
func TestObjectRoundTripHTTPS(t *testing.T) { testObjectRoundTrip(t, true) }

func TestPaginationListObjectsV2(t *testing.T) {
	srv := NewServer(t, false)
	c := srv.S3
	_, _ = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("pages")})
	for i := 0; i < 7; i++ {
		_, err := c.PutObject(bg, &awss3.PutObjectInput{Bucket: aws.String("pages"), Key: aws.String(fmt.Sprintf("k%02d", i)), Body: strings.NewReader("x")})
		require.NoError(t, err)
	}
	p := awss3.NewListObjectsV2Paginator(c, &awss3.ListObjectsV2Input{Bucket: aws.String("pages"), MaxKeys: aws.Int32(3)})
	n, pages := 0, 0
	for p.HasMorePages() {
		page, err := p.NextPage(bg)
		require.NoError(t, err)
		n += len(page.Contents)
		pages++
	}
	assert.Equal(t, 7, n)
	assert.Equal(t, 3, pages)
}

func TestVersioningSDK(t *testing.T) {
	srv := NewServer(t, false)
	c := srv.S3
	_, _ = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("versions")})
	_, err := c.PutBucketVersioning(bg, &awss3.PutBucketVersioningInput{Bucket: aws.String("versions"),
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}})
	require.NoError(t, err)
	v, err := c.GetBucketVersioning(bg, &awss3.GetBucketVersioningInput{Bucket: aws.String("versions")})
	require.NoError(t, err)
	assert.Equal(t, types.BucketVersioningStatusEnabled, v.Status)

	p1, _ := c.PutObject(bg, &awss3.PutObjectInput{Bucket: aws.String("versions"), Key: aws.String("k"), Body: strings.NewReader("1")})
	_, _ = c.PutObject(bg, &awss3.PutObjectInput{Bucket: aws.String("versions"), Key: aws.String("k"), Body: strings.NewReader("2")})
	d, err := c.DeleteObject(bg, &awss3.DeleteObjectInput{Bucket: aws.String("versions"), Key: aws.String("k")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(d.DeleteMarker))

	old, err := c.GetObject(bg, &awss3.GetObjectInput{Bucket: aws.String("versions"), Key: aws.String("k"), VersionId: p1.VersionId})
	require.NoError(t, err)
	b, _ := io.ReadAll(old.Body)
	assert.Equal(t, "1", string(b))

	lv, err := c.ListObjectVersions(bg, &awss3.ListObjectVersionsInput{Bucket: aws.String("versions")})
	require.NoError(t, err)
	assert.Len(t, lv.Versions, 2)
	require.Len(t, lv.DeleteMarkers, 1)
	assert.True(t, aws.ToBool(lv.DeleteMarkers[0].IsLatest))
}

func TestMultipartManagerUploadDownload(t *testing.T) {
	for _, tls := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%v", tls), func(t *testing.T) {
			srv := NewServer(t, tls)
			c := srv.S3
			_, _ = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("multi")})
			data := make([]byte, 12<<20)
			_, _ = rand.Read(data)
			up := manager.NewUploader(c, func(u *manager.Uploader) { u.PartSize = 5 << 20 })
			out, err := up.Upload(bg, &awss3.PutObjectInput{Bucket: aws.String("multi"), Key: aws.String("big.bin"),
				Body: bytes.NewReader(data), ChecksumAlgorithm: types.ChecksumAlgorithmCrc32})
			require.NoError(t, err)
			assert.True(t, strings.HasSuffix(strings.Trim(aws.ToString(out.ETag), `"`), "-3"))

			dl := manager.NewDownloader(c, func(d *manager.Downloader) { d.PartSize = 4 << 20 })
			buf := manager.NewWriteAtBuffer(nil)
			n, err := dl.Download(bg, buf, &awss3.GetObjectInput{Bucket: aws.String("multi"), Key: aws.String("big.bin")})
			require.NoError(t, err)
			assert.Equal(t, int64(len(data)), n)
			assert.True(t, bytes.Equal(data, buf.Bytes()))

			attrs, err := c.GetObjectAttributes(bg, &awss3.GetObjectAttributesInput{Bucket: aws.String("multi"), Key: aws.String("big.bin"),
				ObjectAttributes: []types.ObjectAttributes{types.ObjectAttributesObjectParts, types.ObjectAttributesObjectSize}})
			require.NoError(t, err)
			assert.Equal(t, int64(len(data)), aws.ToInt64(attrs.ObjectSize))
			assert.Equal(t, int32(3), aws.ToInt32(attrs.ObjectParts.TotalPartsCount))
		})
	}
}

func TestMultipartLowLevel(t *testing.T) {
	srv := NewServer(t, false)
	c := srv.S3
	_, _ = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("mpu")})
	cr, err := c.CreateMultipartUpload(bg, &awss3.CreateMultipartUploadInput{Bucket: aws.String("mpu"), Key: aws.String("k")})
	require.NoError(t, err)
	_, err = c.UploadPart(bg, &awss3.UploadPartInput{Bucket: aws.String("mpu"), Key: aws.String("k"), UploadId: cr.UploadId,
		PartNumber: aws.Int32(1), Body: strings.NewReader("part")})
	require.NoError(t, err)
	ups, err := c.ListMultipartUploads(bg, &awss3.ListMultipartUploadsInput{Bucket: aws.String("mpu")})
	require.NoError(t, err)
	assert.Len(t, ups.Uploads, 1)
	parts, err := c.ListParts(bg, &awss3.ListPartsInput{Bucket: aws.String("mpu"), Key: aws.String("k"), UploadId: cr.UploadId})
	require.NoError(t, err)
	assert.Len(t, parts.Parts, 1)
	_, err = c.AbortMultipartUpload(bg, &awss3.AbortMultipartUploadInput{Bucket: aws.String("mpu"), Key: aws.String("k"), UploadId: cr.UploadId})
	require.NoError(t, err)
	_, err = c.ListParts(bg, &awss3.ListPartsInput{Bucket: aws.String("mpu"), Key: aws.String("k"), UploadId: cr.UploadId})
	assert.Equal(t, "NoSuchUpload", apiCode(err))
}

func TestPresignedURLs(t *testing.T) {
	srv := NewServer(t, false)
	c := srv.S3
	_, _ = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("presign")})
	ps := awss3.NewPresignClient(c)

	putReq, err := ps.PresignPutObject(bg, &awss3.PutObjectInput{Bucket: aws.String("presign"), Key: aws.String("up.txt")},
		awss3.WithPresignExpires(time.Minute))
	require.NoError(t, err)
	req, _ := http.NewRequest(http.MethodPut, putReq.URL, strings.NewReader("via presign"))
	for k, v := range putReq.SignedHeader {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	getReq, err := ps.PresignGetObject(bg, &awss3.GetObjectInput{Bucket: aws.String("presign"), Key: aws.String("up.txt")})
	require.NoError(t, err)
	resp, err = http.Get(getReq.URL)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "via presign", string(b))

	// Tampering with the URL breaks the signature.
	resp, err = http.Get(strings.Replace(getReq.URL, "up.txt", "other.txt", 1))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestUnauthenticatedRejected(t *testing.T) {
	srv := NewServer(t, false)
	resp, err := http.Get(srv.URL + "/")
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Contains(t, string(b), "<Code>")
}

func TestBucketConfigurations(t *testing.T) {
	srv := NewServer(t, false)
	c := srv.S3
	_, _ = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("cfg-bucket")})

	_, err := c.PutBucketTagging(bg, &awss3.PutBucketTaggingInput{Bucket: aws.String("cfg-bucket"),
		Tagging: &types.Tagging{TagSet: []types.Tag{{Key: aws.String("a"), Value: aws.String("1")}}}})
	require.NoError(t, err)
	bt, err := c.GetBucketTagging(bg, &awss3.GetBucketTaggingInput{Bucket: aws.String("cfg-bucket")})
	require.NoError(t, err)
	assert.Len(t, bt.TagSet, 1)

	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::cfg-bucket/*"}]}`
	_, err = c.PutBucketPolicy(bg, &awss3.PutBucketPolicyInput{Bucket: aws.String("cfg-bucket"), Policy: aws.String(policy)})
	require.NoError(t, err)
	gp, err := c.GetBucketPolicy(bg, &awss3.GetBucketPolicyInput{Bucket: aws.String("cfg-bucket")})
	require.NoError(t, err)
	assert.Contains(t, aws.ToString(gp.Policy), "s3:GetObject")

	_, err = c.PutBucketCors(bg, &awss3.PutBucketCorsInput{Bucket: aws.String("cfg-bucket"), CORSConfiguration: &types.CORSConfiguration{
		CORSRules: []types.CORSRule{{AllowedMethods: []string{"GET"}, AllowedOrigins: []string{"https://app.example.com"}}}}})
	require.NoError(t, err)
	gc, err := c.GetBucketCors(bg, &awss3.GetBucketCorsInput{Bucket: aws.String("cfg-bucket")})
	require.NoError(t, err)
	assert.Len(t, gc.CORSRules, 1)

	req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/cfg-bucket/k", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "https://app.example.com", resp.Header.Get("Access-Control-Allow-Origin"))

	loc, err := c.GetBucketLocation(bg, &awss3.GetBucketLocationInput{Bucket: aws.String("cfg-bucket")})
	require.NoError(t, err)
	assert.Equal(t, types.BucketLocationConstraint(""), loc.LocationConstraint)

	lb, err := c.ListBuckets(bg, &awss3.ListBucketsInput{})
	require.NoError(t, err)
	assert.Len(t, lb.Buckets, 1)

	_, err = c.CreateBucket(bg, &awss3.CreateBucketInput{Bucket: aws.String("cfg-bucket")})
	var owned *types.BucketAlreadyOwnedByYou
	assert.ErrorAs(t, err, &owned)
	_, err = c.DeleteBucket(bg, &awss3.DeleteBucketInput{Bucket: aws.String("nope-bucket")})
	assert.Equal(t, "NoSuchBucket", apiCode(err))
}
