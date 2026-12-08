package kv_test

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	kvbadger "github.com/tguidoux/openaws/pkgs/v1/common/kv/badger"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/kvtest"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	kvpostgres "github.com/tguidoux/openaws/pkgs/v1/common/kv/postgres"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	_ "modernc.org/sqlite"
)

func TestMemoryStore(t *testing.T) {
	kvtest.Run(t, func(t *testing.T) kv.Store { return memory.New() })
}

func TestSQLiteStore(t *testing.T) {
	kvtest.Run(t, func(t *testing.T) kv.Store {
		s, db, err := kvsqlite.Open(filepath.Join(t.TempDir(), "kv.db"))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		return s
	})
}

func TestBadgerStore(t *testing.T) {
	kvtest.Run(t, func(t *testing.T) kv.Store {
		s, err := kvbadger.Open(t.TempDir())
		require.NoError(t, err)
		t.Cleanup(func() { s.Close() })
		return s
	})
}

// TestPostgresStore runs the conformance suite against a real PostgreSQL
// (TEST_POSTGRES_DSN, set by CI). Every subtest gets its own database, like
// the other backends get a fresh store, so the keys one test writes do not
// leak into the next.
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping postgres kv conformance test")
	}
	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { admin.Close() })
	require.NoError(t, admin.Ping())

	kvtest.Run(t, func(t *testing.T) kv.Store {
		// A unique name per database: tests may run in parallel processes.
		name := "kvtest_" + strings.ToLower(hex.EncodeToString(randomSuffix(t)))[:12]
		_, err := admin.Exec("CREATE DATABASE " + name)
		require.NoError(t, err)
		t.Cleanup(func() {
			// Terminate connections that outlived the store before dropping.
			_, _ = admin.Exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name)
			_, _ = admin.Exec("DROP DATABASE " + name)
		})
		s, db, err := kvpostgres.Open(withDatabase(dsn, name))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		return s
	})
}

// withDatabase returns dsn pointing at database name, keeping its other
// parameters (host, port, credentials, sslmode).
func withDatabase(dsn, name string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = "/" + name
	return u.String()
}

func randomSuffix(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 8)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return b
}
