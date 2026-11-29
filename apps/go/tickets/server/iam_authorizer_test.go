package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

func TestTicketsResourceMapper(t *testing.T) {
	account := types.Account{Region: "us-east-1", AccountID: "123456789012"}
	engine := tickets.New(memory.New(), tickets.Options{Account: account})
	ws, err := engine.CreateWorkspace(context.Background(), &tickets.CreateWorkspaceInput{Name: "Acme",
		Tags: []types.Tag{{Key: "env", Value: "prod"}}})
	require.NoError(t, err)
	mapper := ticketsResourceMapper(engine, account)

	call := func(action, body string) *struct {
		action string
		arns   []string
		tags   map[string]string
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("X-Amz-Target", types.TargetPrefix+action)
		target, err := mapper(r, []byte(body))
		require.NoError(t, err)
		require.NotNil(t, target)
		out := &struct {
			action string
			arns   []string
			tags   map[string]string
		}{action: target.Action}
		for _, res := range target.Resources {
			out.arns = append(out.arns, res.ARN)
			out.tags = res.Tags
		}
		return out
	}

	got := call("GetIssue", `{"IssueId":"ENG-1","WorkspaceId":"`+ws.Workspace.WorkspaceId+`"}`)
	assert.Equal(t, "GetIssue", got.action)
	assert.Equal(t, []string{account.ARN(types.ResourceIssue, "ENG-1")}, got.arns, "the most specific resource wins")

	got = call("ListTeams", `{"WorkspaceId":"`+ws.Workspace.WorkspaceId+`"}`)
	assert.Equal(t, []string{ws.Workspace.Arn}, got.arns)
	assert.Equal(t, map[string]string{"env": "prod"}, got.tags)

	got = call("ListWorkspaces", `{}`)
	assert.Empty(t, got.arns)
}
