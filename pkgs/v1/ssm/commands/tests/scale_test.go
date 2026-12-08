package commands_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/agenthub"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/agentproto"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/commands"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/documents"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/instances"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/tags"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/types"
)

func benchEnv(b *testing.B, store kv.Store) *env {
	b.Helper()
	tg := tags.New(store)
	docs, err := documents.New(store, tg, types.Account{AccountID: "1", Region: "r"})
	require.NoError(b, err)
	inst := instances.New(store, tg, instances.Options{})
	return &env{svc: commands.New(store, docs, inst, agenthub.New(), nil), inst: inst, docs: docs, tags: tg}
}

func (e *env) benchInstance(b *testing.B) string {
	b.Helper()
	act, err := e.inst.CreateActivation(context.Background(), &instances.CreateActivationInput{IamRole: "r"})
	require.NoError(b, err)
	reg, err := e.inst.Register(context.Background(), &agentproto.RegisterRequest{ActivationID: act.ActivationID, ActivationCode: act.ActivationCode, AgentInfo: agentproto.AgentInfo{ComputerName: "h"}})
	require.NoError(b, err)
	return reg.InstanceID
}

func BenchmarkListCommands(b *testing.B) {
	for _, n := range []int{1_000, 5_000} {
		store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
		require.NoError(b, err)
		b.Cleanup(func() { db.Close() })
		e := benchEnv(b, store)
		iid := e.benchInstance(b)
		for i := range n {
			_, err := e.svc.Send(context.Background(), &commands.SendCommandInput{
				DocumentName: documents.DocRunShellScript, InstanceIDs: []string{iid},
				Parameters: map[string][]string{"commands": {"echo " + fmt.Sprint(i)}},
			})
			require.NoError(b, err)
		}
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out, err := e.svc.List(context.Background(), &commands.ListCommandsInput{MaxResults: 50})
				require.NoError(b, err)
				require.Len(b, out.Commands, 50)
			}
		})
	}
}

func BenchmarkStats(b *testing.B) {
	store, db, err := kvsqlite.Open(b.TempDir() + "/bench.db")
	require.NoError(b, err)
	b.Cleanup(func() { db.Close() })
	e := benchEnv(b, store)
	iid := e.benchInstance(b)
	for i := range 5_000 {
		_, err := e.svc.Send(context.Background(), &commands.SendCommandInput{
			DocumentName: documents.DocRunShellScript, InstanceIDs: []string{iid},
			Parameters: map[string][]string{"commands": {"echo " + fmt.Sprint(i)}},
		})
		require.NoError(b, err)
	}
	b.ReportAllocs()
	for range b.N {
		_, _, err := e.svc.Stats()
		require.NoError(b, err)
	}
}
