package tests

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	kvpostgres "github.com/tguidoux/openaws/pkgs/v1/common/kv/postgres"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

// TestObjectOperationsOnPostgres runs the object operations against a real
// PostgreSQL when TEST_POSTGRES_DSN is set (CI sets it), and is skipped
// otherwise. Object keys are stored as "<bucket>\x00<key>", so every object
// request lists a key range that contains a NUL byte; a store that sends
// that range as text fails them all with SQLSTATE 22021 (#81).
func TestObjectOperationsOnPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping postgres s3 test")
	}
	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { admin.Close() })
	suffix := make([]byte, 6)
	_, err = rand.Read(suffix)
	require.NoError(t, err)
	name := "s3test_" + hex.EncodeToString(suffix)
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name)
		_, _ = admin.Exec("DROP DATABASE " + name)
	})
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.Path = "/" + name
	store, db, err := kvpostgres.Open(u.String())
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	e := s3.New(store, s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	_, err = e.CreateBucket(ctx, "backups", "")
	require.NoError(t, err)
	for _, key := range []string{"full-2026-12-01", "full-2026-12-08", "incremental/2026-12-02"} {
		put(t, e, "backups", key, "data of "+key)
	}

	// No prefix: the range starts at "backups\x00".
	out, err := e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "backups"})
	require.NoError(t, err)
	keys := objectKeys(out.Objects)
	assert.Equal(t, []string{"full-2026-12-01", "full-2026-12-08", "incremental/2026-12-02"}, keys)

	// A prefix, and a delimiter (common prefixes).
	out, err = e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "backups", Prefix: "full-"})
	require.NoError(t, err)
	assert.Equal(t, []string{"full-2026-12-01", "full-2026-12-08"}, objectKeys(out.Objects))

	out, err = e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "backups", Delimiter: "/"})
	require.NoError(t, err)
	assert.Equal(t, []string{"incremental/"}, out.CommonPrefixes)
	assert.Equal(t, []string{"full-2026-12-01", "full-2026-12-08"}, objectKeys(out.Objects))

	// Version listing.
	v, err := e.ListObjectVersions(ctx, &s3.ListVersionsInput{Bucket: "backups"})
	require.NoError(t, err)
	assert.NotEmpty(t, v.Versions)

	// Delete, then the object is gone from the listing.
	_, err = e.DeleteObject(ctx, "backups", "full-2026-12-01", "", "")
	require.NoError(t, err)
	out, err = e.ListObjects(ctx, &s3.ListObjectsInput{Bucket: "backups"})
	require.NoError(t, err)
	assert.Equal(t, []string{"full-2026-12-08", "incremental/2026-12-02"}, objectKeys(out.Objects))
}

func objectKeys(objects []s3.Object) []string {
	keys := make([]string, len(objects))
	for i, o := range objects {
		keys[i] = o.Key
	}
	return keys
}
