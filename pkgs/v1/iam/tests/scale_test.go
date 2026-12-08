package tests

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

func benchEngine(b *testing.B, users, roles int) (*iam.Engine, string) {
	b.Helper()
	store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	e := iam.New(store, iam.Options{Region: "us-east-1", AccountID: account})
	p, err := e.CreatePolicy(iam.CreatePolicyInput{PolicyName: "bench", PolicyDocument: sqsAll})
	require.NoError(b, err)
	for i := range users {
		u, err := e.CreateUser(iam.CreateUserInput{UserName: fmt.Sprintf("user-%05d", i)})
		require.NoError(b, err)
		require.NoError(b, e.AttachPolicy(iam.KindUser, u.UserName, p.Arn))
	}
	for i := range roles {
		r, err := e.CreateRole(iam.CreateRoleInput{RoleName: fmt.Sprintf("role-%05d", i), AssumeRolePolicyDocument: trustRoot})
		require.NoError(b, err)
		require.NoError(b, e.AttachPolicy(iam.KindRole, r.RoleName, p.Arn))
	}
	return e, p.Arn
}

func BenchmarkGetPolicy(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		e, arn := benchEngine(b, n, n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				p, err := e.GetPolicy(arn)
				require.NoError(b, err)
				require.Equal(b, 2*n, p.AttachmentCount)
			}
		})
	}
}

func BenchmarkListPolicies(b *testing.B) {
	e, _ := benchEngine(b, 10_000, 10_000)
	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		out, _, err := e.ListPolicies(iam.ListPoliciesInput{Scope: "Local"})
		require.NoError(b, err)
		require.Len(b, out, 1)
	}
}

func BenchmarkListUsers(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		e, _ := benchEngine(b, n, 0)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ResetTimer()
			b.ReportAllocs()
			for range b.N {
				users, next, err := e.ListUsers("", iam.Page{MaxItems: 100})
				require.NoError(b, err)
				require.Len(b, users, 100)
				require.NotEmpty(b, next)
			}
		})
	}
}
