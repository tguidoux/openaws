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
