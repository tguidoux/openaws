package tests

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

func BenchmarkListObjects(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
		require.NoError(b, err)
		b.Cleanup(func() { db.Close() })
		e := s3.New(store, s3.Options{})
		_, err = e.CreateBucket(context.Background(), "bench", "")
		require.NoError(b, err)
		for i := range n {
			_, err := e.PutObject(context.Background(), &s3.PutObjectInput{Bucket: "bench", Key: fmt.Sprintf("dir-%02d/file-%06d", i%20, i), Body: bytes.NewReader([]byte("body"))})
			require.NoError(b, err)
		}
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.ListObjects(context.Background(), &s3.ListObjectsInput{Bucket: "bench", MaxKeys: 1000})
				require.NoError(b, err)
				require.Len(b, out.Objects, 1000)
			}
		})
	}
}

// benchBucket fills a bucket with n objects spread over 20 folders.
func benchBucket(b *testing.B, versioned bool, n int) *s3.Engine {
	b.Helper()
	store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	e := s3.New(store, s3.Options{})
	_, err = e.CreateBucket(context.Background(), "bench", "")
	require.NoError(b, err)
	if versioned {
		require.NoError(b, e.PutBucketVersioning(context.Background(), "bench", "Enabled"))
	}
	for i := range n {
		_, err := e.PutObject(context.Background(), &s3.PutObjectInput{Bucket: "bench", Key: fmt.Sprintf("dir-%02d/file-%06d", i%20, i), Body: bytes.NewReader([]byte("body"))})
		require.NoError(b, err)
	}
	return e
}

// BenchmarkBucketPage is what the bucket page of the web UI asks for: one
// page of a folder listing.
func BenchmarkBucketPage(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		e := benchBucket(b, false, n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.ListObjects(context.Background(), &s3.ListObjectsInput{Bucket: "bench", Delimiter: "/", MaxKeys: 1000})
				require.NoError(b, err)
				require.Len(b, out.CommonPrefixes, 20)
			}
		})
	}
}

// BenchmarkListObjectVersions is the version listing of a bucket page.
func BenchmarkListObjectVersions(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		e := benchBucket(b, true, n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.ListObjectVersions(context.Background(), &s3.ListVersionsInput{Bucket: "bench", MaxKeys: 1000})
				require.NoError(b, err)
				require.Len(b, out.Versions, 1000)
			}
		})
	}
}

// benchBucketT is benchBucket for tests.
func benchBucketT(t *testing.T, n int) *s3.Engine {
	t.Helper()
	store, db, err := kvsqlite.Open(t.TempDir() + "/bench.db")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	e := s3.New(store, s3.Options{})
	_, err = e.CreateBucket(context.Background(), "bench", "")
	require.NoError(t, err)
	for i := range n {
		_, err := e.PutObject(context.Background(), &s3.PutObjectInput{Bucket: "bench", Key: fmt.Sprintf("dir-%02d/file-%06d", i%20, i), Body: bytes.NewReader([]byte("body"))})
		require.NoError(t, err)
	}
	return e
}
