package tests

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
)

func BenchmarkDashboardShares(b *testing.B) {
	store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	e := cloudwatch.New(store, cloudwatch.Options{})
	body := []byte(`{ "widgets" : [ ], "start":"-PT6H" }`)
	for i := range 2_000 {
		name := fmt.Sprintf("dash-%04d", i)
		_, err := e.PutDashboard(acct, name, body, "alice")
		require.NoError(b, err)
		_, _, err = e.CreateDashboardShare(acct, name, "alice", time.Now().Add(time.Hour), "", "")
		require.NoError(b, err)
	}
	b.ReportAllocs()
	for range b.N {
		shares, err := e.DashboardShares(acct, "dash-1000")
		require.NoError(b, err)
		require.Len(b, shares, 1)
	}
}

func BenchmarkListDashboards(b *testing.B) {
	store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	e := cloudwatch.New(store, cloudwatch.Options{})
	body := []byte(`{ "widgets" : [ ], "start":"-PT6H" }`)
	for i := range 10_000 {
		_, err := e.PutDashboard(acct, fmt.Sprintf("dash-%05d", i), body, "alice")
		require.NoError(b, err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		page, next, err := e.ListDashboards(acct, "", "", 100)
		require.NoError(b, err)
		require.Len(b, page, 100)
		require.NotEmpty(b, next)
	}
}
