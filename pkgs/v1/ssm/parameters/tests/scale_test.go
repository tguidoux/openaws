package parameters_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/parameters"
)

// benchEnv fills a store with n parameters spread over 10 paths, half of
// them SecureString, so list paths pay for both decode and decrypt costs.
func benchEnv(b *testing.B, store kv.Store, n int) *env {
	b.Helper()
	e := newEnv(&testing.T{}, store, parameters.Options{})
	for i := range n {
		typ := parameters.TypeString
		if i%2 == 0 {
			typ = parameters.TypeSecureString
		}
		v := fmt.Sprintf("value-%d", i)
		_, err := e.svc.Put(context.Background(), &parameters.PutParameterInput{
			Name:  fmt.Sprintf("/svc%d/app%d/key%d", i%10, i%37, i),
			Value: &v,
			Type:  typ,
		})
		if err != nil {
			b.Fatal(err)
		}
	}
	return e
}

func sqliteBench(b *testing.B) kv.Store {
	b.Helper()
	s, db, err := sqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	return s
}

func BenchmarkDescribeParameters(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		store := sqliteBench(b)
		e := benchEnv(b, store, n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.svc.Describe(context.Background(), &parameters.DescribeParametersInput{MaxResults: 50})
				require.NoError(b, err)
				require.Len(b, out.Parameters, 50)
			}
		})
	}
}

func BenchmarkGetByPath(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		store := sqliteBench(b)
		e := benchEnv(b, store, n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.svc.GetByPath(context.Background(), &parameters.GetParametersByPathInput{Path: "/svc1", Recursive: true, MaxResults: 10})
				require.NoError(b, err)
				require.Len(b, out.Parameters, 10)
			}
		})
	}
}

func BenchmarkCounts(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		store := sqliteBench(b)
		e := benchEnv(b, store, n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				_, err := e.svc.Counts()
				require.NoError(b, err)
			}
		})
	}
}
