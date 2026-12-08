package tests

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
	_ "modernc.org/sqlite"
)

func benchEngine(b *testing.B, store kv.Store) (*tickets.Engine, string, string) {
	b.Helper()
	e := tickets.New(store, tickets.Options{Account: types.Account{Region: "us-east-1", AccountID: "123456789012"}})
	ws, err := e.CreateWorkspace(context.Background(), &tickets.CreateWorkspaceInput{Name: "Acme Corp"})
	require.NoError(b, err)
	team, err := e.CreateTeam(context.Background(), &tickets.CreateTeamInput{WorkspaceId: ws.Workspace.WorkspaceId, Key: "ENG", Name: "Engineering"})
	require.NoError(b, err)
	return e, ws.Workspace.WorkspaceId, team.Team.TeamId
}

func BenchmarkListIssues(b *testing.B) {
	for _, n := range []int{1_000, 10_000} {
		store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
		require.NoError(b, err)
		b.Cleanup(func() { db.Close() })
		e, wsID, teamID := benchEngine(b, store)
		for i := range n {
			_, err := e.CreateIssue(context.Background(), &tickets.CreateIssueInput{
				TeamId: teamID, Title: fmt.Sprintf("Issue %d", i), Description: "A reasonably long description that makes every issue record a few hundred bytes.",
			})
			require.NoError(b, err)
		}
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.ListIssues(context.Background(), &tickets.ListIssuesInput{WorkspaceId: wsID, ListInput: tickets.ListInput{MaxResults: 50}})
				require.NoError(b, err)
				require.Len(b, out.Issues, 50)
			}
		})
	}
}
