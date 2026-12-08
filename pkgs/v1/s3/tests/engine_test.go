package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

var ctx = context.Background()

func newEngine(t *testing.T) *s3.Engine {
	t.Helper()
	return s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
}

func put(t *testing.T, e *s3.Engine, bucket, key, body string) *s3.Object {
	t.Helper()
	o, err := e.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader(body)})
	require.NoError(t, err)
	return o
}

func read(t *testing.T, e *s3.Engine, o *s3.Object) string {
	t.Helper()
	rc, err := e.OpenObject(o)
	require.NoError(t, err)
	defer rc.Close()
	b, err := io.ReadAll(rc)
	require.NoError(t, err)
	return string(b)
}

func TestBucketLifecycle(t *testing.T) {
	e := newEngine(t)
	_, err := e.CreateBucket(ctx, "my-bucket", "")
	require.NoError(t, err)
	_, err = e.CreateBucket(ctx, "my-bucket", "")
	assert.True(t, s3.IsCode(err, s3.CodeBucketAlreadyOwnedByYou))
	_, err = e.CreateBucket(ctx, "Bad_Name", "")
	assert.True(t, s3.IsCode(err, s3.CodeInvalidBucketName))
	_, err = e.CreateBucket(ctx, "other", "eu-west-1")
	assert.Error(t, err)

	put(t, e, "my-bucket", "a", "x")
	assert.True(t, s3.IsCode(e.DeleteBucket(ctx, "my-bucket"), s3.CodeBucketNotEmpty))
	_, err = e.DeleteObject(ctx, "my-bucket", "a", "", "")
	require.NoError(t, err)
	require.NoError(t, e.DeleteBucket(ctx, "my-bucket"))
	_, err = e.GetBucket(ctx, "my-bucket")
	assert.True(t, s3.IsCode(err, s3.CodeNoSuchBucket))
}

func TestPutGetOverwriteUnversioned(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "b1-bucket", "")
	o := put(t, e, "b1-bucket", "dir/file.txt", "hello")
	assert.Equal(t, "5d41402abc4b2a76b9719d911017c592", o.ETag)
	assert.Equal(t, s3.NullVersionID, o.VersionID)
	put(t, e, "b1-bucket", "dir/file.txt", "world!")
	cur, err := e.HeadObject(ctx, "b1-bucket", "dir/file.txt", "")
	require.NoError(t, err)
	assert.Equal(t, "world!", read(t, e, cur))
	b, _ := e.GetBucket(ctx, "b1-bucket")
	assert.Equal(t, int64(1), b.ObjectCount)
	assert.Equal(t, int64(6), b.Size)
}

func TestContentMD5AndChecksum(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "b1-bucket", "")
	_, err := e.PutObject(ctx, &s3.PutObjectInput{Bucket: "b1-bucket", Key: "k", Body: strings.NewReader("hello"), ContentMD5: "AAAAAAAAAAAAAAAAAAAAAA=="})
	assert.True(t, s3.IsCode(err, s3.CodeBadDigest))

	want := s3.ChecksumOf(s3.ChecksumCRC32C, []byte("hello"))
	o, err := e.PutObject(ctx, &s3.PutObjectInput{Bucket: "b1-bucket", Key: "k", Body: strings.NewReader("hello"),
		Checksum: &s3.ChecksumInput{Algorithm: s3.ChecksumCRC32C, Expected: func() string { return want }}})
	require.NoError(t, err)
	assert.Equal(t, want, o.Checksum.Value)
	_, err = e.PutObject(ctx, &s3.PutObjectInput{Bucket: "b1-bucket", Key: "k", Body: strings.NewReader("hellO"),
		Checksum: &s3.ChecksumInput{Algorithm: s3.ChecksumCRC32C, Expected: func() string { return want }}})
	assert.True(t, s3.IsCode(err, s3.CodeBadDigest))
}

func TestConditionalWrites(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "b1-bucket", "")
	_, err := e.PutObject(ctx, &s3.PutObjectInput{Bucket: "b1-bucket", Key: "k", Body: strings.NewReader("1"), IfNoneMatch: "*"})
	require.NoError(t, err)
	_, err = e.PutObject(ctx, &s3.PutObjectInput{Bucket: "b1-bucket", Key: "k", Body: strings.NewReader("2"), IfNoneMatch: "*"})
	assert.True(t, s3.IsCode(err, s3.CodePreconditionFailed))
}

func TestVersioning(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "vb-bucket", "")
	require.NoError(t, e.PutBucketVersioning(ctx, "vb-bucket", s3.VersioningEnabled))
	v1 := put(t, e, "vb-bucket", "k", "one")
	v2 := put(t, e, "vb-bucket", "k", "two")
	assert.NotEqual(t, v1.VersionID, v2.VersionID)

	old, err := e.HeadObject(ctx, "vb-bucket", "k", v1.VersionID)
	require.NoError(t, err)
	assert.Equal(t, "one", read(t, e, old))

	del, err := e.DeleteObject(ctx, "vb-bucket", "k", "", "")
	require.NoError(t, err)
	assert.True(t, del.DeleteMarker)
	dm, err := e.HeadObject(ctx, "vb-bucket", "k", "")
	assert.True(t, s3.IsCode(err, s3.CodeNoSuchKey))
	require.NotNil(t, dm)
	assert.True(t, dm.DeleteMarker)

	list, err := e.ListObjectVersions(ctx, &s3.ListVersionsInput{Bucket: "vb-bucket"})
	require.NoError(t, err)
	require.Len(t, list.Versions, 3)
	assert.True(t, list.Versions[0].DeleteMarker)
	assert.True(t, list.Versions[0].IsLatest)
	assert.Equal(t, v2.VersionID, list.Versions[1].VersionID)

	// Removing the delete marker restores v2.
	_, err = e.DeleteObject(ctx, "vb-bucket", "k", del.VersionID, "")
	require.NoError(t, err)
	cur, err := e.HeadObject(ctx, "vb-bucket", "k", "")
	require.NoError(t, err)
	assert.Equal(t, v2.VersionID, cur.VersionID)

	// Pagination over versions.
	page, err := e.ListObjectVersions(ctx, &s3.ListVersionsInput{Bucket: "vb-bucket", MaxKeys: 1})
	require.NoError(t, err)
	assert.True(t, page.IsTruncated)
	page2, err := e.ListObjectVersions(ctx, &s3.ListVersionsInput{Bucket: "vb-bucket", MaxKeys: 1, KeyMarker: page.NextKeyMarker, VersionIDMarker: page.NextVersionIDMarker})
	require.NoError(t, err)
	require.Len(t, page2.Versions, 1)
	assert.Equal(t, v1.VersionID, page2.Versions[0].VersionID)
	assert.False(t, page2.IsTruncated)
}

func TestListObjectsDelimiterAndPagination(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "lb-bucket", "")
	for _, k := range []string{"a.txt", "photos/2024/1.jpg", "photos/2024/2.jpg", "photos/2025/1.jpg", "z.txt"} {
		put(t, e, "lb-bucket", k, "x")
	}
	out, err := e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "lb-bucket", Delimiter: "/"})
	require.NoError(t, err)
	assert.Equal(t, []string{"photos/"}, out.CommonPrefixes)
	require.Len(t, out.Objects, 2)

	out, err = e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "lb-bucket", Prefix: "photos/", Delimiter: "/"})
	require.NoError(t, err)
	assert.Equal(t, []string{"photos/2024/", "photos/2025/"}, out.CommonPrefixes)

	var keys []string
	marker := ""
	for {
		page, err := e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "lb-bucket", MaxKeys: 2, StartAfter: marker})
		require.NoError(t, err)
		for _, o := range page.Objects {
			keys = append(keys, o.Key)
		}
		if !page.IsTruncated {
			break
		}
		marker = page.NextMarker
	}
	assert.Len(t, keys, 5)

	page, err := e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "lb-bucket", Delimiter: "/", MaxKeys: 2})
	require.NoError(t, err)
	assert.True(t, page.IsTruncated)
	page, err = e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "lb-bucket", Delimiter: "/", MaxKeys: 2, StartAfter: page.NextMarker})
	require.NoError(t, err)
	assert.Equal(t, "z.txt", page.Objects[0].Key)
	assert.Empty(t, page.CommonPrefixes)
}

func TestMultipartUpload(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "mb-bucket", "")
	u, err := e.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: "mb-bucket", Key: "big", ChecksumAlgorithm: s3.ChecksumSHA256})
	require.NoError(t, err)
	assert.Equal(t, s3.ChecksumTypeComposite, u.ChecksumType)

	p1 := make([]byte, s3.MinPartSize)
	_, _ = rand.Read(p1)
	p2 := []byte("tail")
	part1, err := e.UploadPart(ctx, &s3.UploadPartInput{Bucket: "mb-bucket", Key: "big", UploadID: u.UploadID, PartNumber: 1, Body: bytes.NewReader(p1)})
	require.NoError(t, err)
	part2, err := e.UploadPart(ctx, &s3.UploadPartInput{Bucket: "mb-bucket", Key: "big", UploadID: u.UploadID, PartNumber: 2, Body: bytes.NewReader(p2)})
	require.NoError(t, err)

	parts, err := e.ListParts(ctx, "mb-bucket", "big", u.UploadID, 0, 0)
	require.NoError(t, err)
	assert.Len(t, parts.Parts, 2)

	_, err = e.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: "mb-bucket", Key: "big", UploadID: u.UploadID,
		Parts: []s3.CompletedPart{{PartNumber: 2, ETag: part2.ETag}, {PartNumber: 1, ETag: part1.ETag}}})
	assert.True(t, s3.IsCode(err, s3.CodeInvalidPartOrder))

	obj, err := e.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: "mb-bucket", Key: "big", UploadID: u.UploadID,
		Parts: []s3.CompletedPart{{PartNumber: 1, ETag: `"` + part1.ETag + `"`}, {PartNumber: 2, ETag: part2.ETag}}})
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(obj.ETag, "-2"))
	assert.True(t, strings.HasSuffix(obj.Checksum.Value, "-2"))
	assert.Equal(t, int64(len(p1)+len(p2)), obj.Size)
	assert.Equal(t, string(p1)+string(p2), read(t, e, obj))

	start, length, err := obj.PartRange(2)
	require.NoError(t, err)
	assert.Equal(t, int64(len(p1)), start)
	assert.Equal(t, int64(4), length)

	_, err = e.ListParts(ctx, "mb-bucket", "big", u.UploadID, 0, 0)
	assert.True(t, s3.IsCode(err, s3.CodeNoSuchUpload))
}

func TestMultipartSmallPartRejected(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "mb-bucket", "")
	u, _ := e.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: "mb-bucket", Key: "k"})
	a, _ := e.UploadPart(ctx, &s3.UploadPartInput{Bucket: "mb-bucket", Key: "k", UploadID: u.UploadID, PartNumber: 1, Body: strings.NewReader("a")})
	b, _ := e.UploadPart(ctx, &s3.UploadPartInput{Bucket: "mb-bucket", Key: "k", UploadID: u.UploadID, PartNumber: 2, Body: strings.NewReader("b")})
	_, err := e.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: "mb-bucket", Key: "k", UploadID: u.UploadID,
		Parts: []s3.CompletedPart{{PartNumber: 1, ETag: a.ETag}, {PartNumber: 2, ETag: b.ETag}}})
	assert.True(t, s3.IsCode(err, s3.CodeEntityTooSmall))
	require.NoError(t, e.AbortMultipartUpload(ctx, "mb-bucket", "k", u.UploadID))
	assert.NoError(t, e.DeleteBucket(ctx, "mb-bucket"))
}

func TestCopyObjectAndTagging(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "src", "")
	_, _ = e.CreateBucket(ctx, "dst", "")
	_, err := e.PutObject(ctx, &s3.PutObjectInput{Bucket: "src", Key: "k", Body: strings.NewReader("data"),
		Meta: s3.ObjectMeta{ContentType: "text/plain", Metadata: map[string]string{"a": "1"}}, Tags: map[string]string{"t": "v"}})
	require.NoError(t, err)
	obj, _, err := e.CopyObject(ctx, &s3.CopyObjectInput{SrcBucket: "src", SrcKey: "k", Bucket: "dst", Key: "copy"})
	require.NoError(t, err)
	assert.Equal(t, "text/plain", obj.Meta.ContentType)
	assert.Equal(t, map[string]string{"t": "v"}, obj.Tags)
	assert.Equal(t, "data", read(t, e, obj))

	_, _, err = e.CopyObject(ctx, &s3.CopyObjectInput{SrcBucket: "src", SrcKey: "k", Bucket: "src", Key: "k"})
	assert.True(t, s3.IsCode(err, s3.CodeInvalidRequest))

	_, err = e.PutObjectTagging(ctx, "dst", "copy", "", map[string]string{"x": "y"})
	require.NoError(t, err)
	got, err := e.GetObjectTagging(ctx, "dst", "copy", "")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"x": "y"}, got.Tags)
}

func TestDeleteObjects(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "b-bucket", "")
	var ids []s3.ObjectIdentifier
	for i := 0; i < 3; i++ {
		put(t, e, "b-bucket", fmt.Sprintf("k%d", i), "x")
		ids = append(ids, s3.ObjectIdentifier{Key: fmt.Sprintf("k%d", i)})
	}
	deleted, failed, err := e.DeleteObjects(ctx, "b-bucket", ids)
	require.NoError(t, err)
	assert.Len(t, deleted, 3)
	assert.Empty(t, failed)
	out, _ := e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "b-bucket"})
	assert.Empty(t, out.Objects)
}

func TestRanges(t *testing.T) {
	r, ok := s3.ParseRange("bytes=2-4")
	require.True(t, ok)
	start, n, err := r.Resolve(10)
	require.NoError(t, err)
	assert.Equal(t, [2]int64{2, 3}, [2]int64{start, n})
	r, _ = s3.ParseRange("bytes=-3")
	start, n, _ = r.Resolve(10)
	assert.Equal(t, [2]int64{7, 3}, [2]int64{start, n})
	r, _ = s3.ParseRange("bytes=20-")
	_, _, err = r.Resolve(10)
	assert.Error(t, err)
	_, ok = s3.ParseRange("bytes=1-2,4-5")
	assert.False(t, ok)
}

func TestCORSMatching(t *testing.T) {
	rules := []s3.CORSRule{{AllowedOrigins: []string{"https://*.example.com"}, AllowedMethods: []string{"GET"}, AllowedHeaders: []string{"x-amz-*"}}}
	assert.NotNil(t, s3.MatchCORS(rules, "https://app.example.com", "GET", []string{"x-amz-date"}))
	assert.Nil(t, s3.MatchCORS(rules, "https://evil.com", "GET", nil))
	assert.Nil(t, s3.MatchCORS(rules, "https://app.example.com", "PUT", nil))
}

func TestBucketPolicyValidation(t *testing.T) {
	e := newEngine(t)
	_, _ = e.CreateBucket(ctx, "pb-bucket", "")
	assert.True(t, s3.IsCode(e.PutBucketPolicy(ctx, "pb-bucket", "not json"), s3.CodeMalformedPolicy))
	require.NoError(t, e.PutBucketPolicy(ctx, "pb-bucket", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::pb-bucket/*"}]}`))
	b, _ := e.GetBucket(ctx, "pb-bucket")
	assert.Contains(t, b.Policy, "s3:GetObject")
}

func TestGCRemovesOrphansAfterTwoRuns(t *testing.T) {
	data := s3.NewMemoryData()
	e := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "1", Data: data})
	_, _ = e.CreateBucket(ctx, "b-bucket", "")
	put(t, e, "b-bucket", "k", "keep")
	_, _ = data.Put("orphan0000", strings.NewReader("x"))
	n, err := e.RunGC(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	n, _ = e.RunGC(ctx)
	assert.Equal(t, 1, n)
	ids, _ := data.List()
	assert.Len(t, ids, 1)
}

func TestFilesystemData(t *testing.T) {
	d, err := s3.NewFilesystemData(t.TempDir())
	require.NoError(t, err)
	_, err = d.Put("abcdef", strings.NewReader("content"))
	require.NoError(t, err)
	rc, err := d.Open("abcdef")
	require.NoError(t, err)
	_, _ = rc.Seek(3, io.SeekStart)
	b, _ := io.ReadAll(rc)
	rc.Close()
	assert.Equal(t, "tent", string(b))
	ids, _ := d.List()
	assert.Equal(t, []string{"abcdef"}, ids)
	require.NoError(t, d.Delete("abcdef"))
	_, err = d.Open("abcdef")
	assert.ErrorIs(t, err, s3.ErrDataNotFound)
	_, err = d.Put("../x", strings.NewReader(""))
	assert.Error(t, err)
}

func TestBucketTagResourceAndCreateTags(t *testing.T) {
	e := newEngine(t)
	_, err := e.CreateBucketWithTags(ctx, "tagged", "", map[string]string{"env": "dev"})
	require.NoError(t, err)
	_, err = e.CreateBucketWithTags(ctx, "badtags", "", map[string]string{"aws:x": "1"})
	assert.True(t, s3.IsCode(err, s3.CodeInvalidTag))

	require.NoError(t, e.TagBucket(ctx, "tagged", map[string]string{"team": "core", "env": "prod"}))
	b, err := e.GetBucket(ctx, "tagged")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "prod", "team": "core"}, b.Tags)

	require.NoError(t, e.UntagBucket(ctx, "tagged", []string{"env", "missing"}))
	b, _ = e.GetBucket(ctx, "tagged")
	assert.Equal(t, map[string]string{"team": "core"}, b.Tags)
	require.NoError(t, e.UntagBucket(ctx, "tagged", []string{"team"}))
	b, _ = e.GetBucket(ctx, "tagged")
	assert.Nil(t, b.Tags)

	many := map[string]string{}
	for i := 0; i < 51; i++ {
		many[fmt.Sprintf("k%d", i)] = "v"
	}
	assert.True(t, s3.IsCode(e.TagBucket(ctx, "tagged", many), s3.CodeInvalidTag))
	assert.True(t, s3.IsCode(e.TagBucket(ctx, "nobucket", map[string]string{"a": "b"}), s3.CodeNoSuchBucket))
}

func TestParseBucketArn(t *testing.T) {
	for arn, want := range map[string]string{
		"arn:aws:s3:::photos":                             "photos",
		"arn:aws:s3:us-east-1:123456789012:bucket/photos": "photos",
		"arn:aws-cn:s3:::photos":                          "photos",
	} {
		got, err := s3.ParseBucketArn(arn)
		require.NoError(t, err, arn)
		assert.Equal(t, want, got, arn)
	}
	for _, arn := range []string{
		"arn:aws:s3:::photos/key", "arn:aws:s3:us-east-1:123456789012:accesspoint/ap",
		"arn:aws:s3:us-east-1:123456789012:job/1", "arn:aws:s3:::", "arn:aws:sqs:::q", "photos",
		"arn:aws:s3:us-east-1::bucket/photos",
	} {
		_, err := s3.ParseBucketArn(arn)
		assert.True(t, s3.IsCode(err, s3.CodeInvalidRequest), arn)
	}
}

// TestListObjectVersionsPagesMatchWholeListing walks a versioned bucket with
// key and version markers, one and several entries per page, and checks that
// the pages join up to exactly the unbounded listing: same versions, same
// order, no gaps or repeats.
func TestListObjectVersionsPagesMatchWholeListing(t *testing.T) {
	e := newEngine(t)
	_, err := e.CreateBucket(ctx, "paged-versions", "")
	require.NoError(t, err)
	require.NoError(t, e.PutBucketVersioning(ctx, "paged-versions", "Enabled"))
	// Three versions of each of five keys, plus a folder.
	for k := range 5 {
		key := fmt.Sprintf("obj-%d", k)
		for v := range 3 {
			put(t, e, "paged-versions", key, fmt.Sprintf("value %d of %s", v, key))
		}
	}
	put(t, e, "paged-versions", "folder/inner", "in a folder")

	whole, err := e.ListObjectVersions(ctx, &s3.ListVersionsInput{Bucket: "paged-versions"})
	require.NoError(t, err)
	require.Len(t, whole.Versions, 16)
	assert.False(t, whole.IsTruncated)

	type ref struct{ key, version string }
	want := make([]ref, len(whole.Versions))
	for i, v := range whole.Versions {
		want[i] = ref{v.Key, v.VersionID}
	}
	latest := map[string]bool{}
	for _, v := range whole.Versions {
		latest[v.Key] = latest[v.Key] || v.IsLatest
	}
	for _, v := range whole.Versions {
		assert.Equal(t, v.VersionID == newestVersion(whole.Versions, v.Key), v.IsLatest, "IsLatest for %s", v.Key)
	}

	for _, size := range []int{1, 2, 7, 1000} {
		var got []ref
		pages := 0
		in := &s3.ListVersionsInput{Bucket: "paged-versions", MaxKeys: size}
		for {
			page, err := e.ListObjectVersions(ctx, in)
			require.NoError(t, err)
			for _, v := range page.Versions {
				got = append(got, ref{v.Key, v.VersionID})
			}
			pages++
			if !page.IsTruncated {
				break
			}
			require.NotEmpty(t, page.NextKeyMarker, "a truncated page names the next key")
			in.KeyMarker, in.VersionIDMarker = page.NextKeyMarker, page.NextVersionIDMarker
		}
		assert.Equal(t, want, got, "page size %d", size)
		if size < 16 {
			assert.Equal(t, (16+size-1)/size, pages, "page size %d", size)
		}
	}
}

// newestVersion is the version ID of the newest version of key among vs.
func newestVersion(vs []s3.Object, key string) string {
	for _, v := range vs {
		if v.Key == key && v.IsLatest {
			return v.VersionID
		}
	}
	return ""
}
