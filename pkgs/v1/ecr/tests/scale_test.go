package tests

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

func benchEngine(b *testing.B) *ecr.Engine {
	b.Helper()
	store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	e, err := ecr.New(store, ecr.Options{Region: "us-east-1", AccountID: "123456789012", Secret: []byte("bench-secret"), Blobs: blob.NewMemory()})
	require.NoError(b, err)
	return e
}

const benchManifest = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:0000000000000000000000000000000000000000000000000000000000000000","size":7061},"layers":[]}`

func BenchmarkListRepositories(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		e := benchEngine(b)
		for i := range 100 {
			_, err := e.CreateRepository(context.Background(), ecr.CreateRepositoryInput{RepositoryName: fmt.Sprintf("repo-%03d", i)})
			require.NoError(b, err)
		}
		for i := range n {
			_, err := e.PutImage(context.Background(), ecr.PutImageInput{
				RepositoryName: fmt.Sprintf("repo-%03d", i%100), ImageManifest: benchManifest, ImageTag: fmt.Sprintf("tag-%d", i),
			})
			require.NoError(b, err)
		}
		b.Run(fmt.Sprintf("images=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				repos, _, err := e.ListRepositories(context.Background(), 100, "", nil, "")
				require.NoError(b, err)
				require.Len(b, repos, 100)
			}
		})
	}
}
