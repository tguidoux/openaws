package tests

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/tickets/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

func newHandler() *handlers.Handler {
	return handlers.NewHandler(tickets.New(memory.New(), tickets.Options{}), logger.New("test", logger.UncontextualLoggerType, slog.LevelError))
}

func call(t *testing.T, h http.Handler, action string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(data))
	req.Header.Set("Content-Type", handlers.JSONContentType)
	req.Header.Set(handlers.TargetHeader, handlers.TargetPrefix+action)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestWireFormat(t *testing.T) {
	h := newHandler()
	rec, ws := call(t, h, "CreateWorkspace", map[string]any{"Name": "Acme"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, handlers.JSONContentType, rec.Header().Get("Content-Type"))
	assert.NotEmpty(t, rec.Header().Get("X-Amzn-RequestId"))
	wsID := ws["Workspace"].(map[string]any)["WorkspaceId"].(string)
	_, isFloat := ws["Workspace"].(map[string]any)["CreatedAt"].(float64)
	assert.True(t, isFloat, "timestamps are epoch seconds")

	rec, team := call(t, h, "CreateTeam", map[string]any{"WorkspaceId": wsID, "Key": "ENG", "Name": "Eng"})
	require.Equal(t, http.StatusOK, rec.Code)
	teamID := team["Team"].(map[string]any)["TeamId"].(string)
	rec, issue := call(t, h, "CreateIssue", map[string]any{"TeamId": teamID, "Title": "Bug"})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ENG-1", issue["Issue"].(map[string]any)["Identifier"])

	rec, _ = call(t, h, "DeleteIssue", map[string]any{"IssueId": "ENG-1"})
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{}`, rec.Body.String())
}

func TestErrors(t *testing.T) {
	h := newHandler()
	cases := []struct {
		action string
		body   any
		status int
		code   string
	}{
		{"NoSuchAction", map[string]any{}, http.StatusBadRequest, "UnknownOperationException"},
		{"GetWorkspace", map[string]any{"WorkspaceId": "ws-missing"}, http.StatusNotFound, "ResourceNotFoundException"},
		{"CreateWorkspace", map[string]any{}, http.StatusBadRequest, "ValidationException"},
		{"CreateWorkspace", "not an object", http.StatusBadRequest, "SerializationException"},
	}
	for _, c := range cases {
		rec, out := call(t, h, c.action, c.body)
		assert.Equal(t, c.status, rec.Code, c.action)
		assert.Equal(t, c.code, out["__type"], c.action)
		assert.Equal(t, c.code, rec.Header().Get("X-Amzn-ErrorType"), c.action)
		assert.NotEmpty(t, out["message"], c.action)
	}

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	req.Header.Set(handlers.TargetHeader, "AmazonSSM.GetParameter")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestActionsRegistered(t *testing.T) {
	actions := newHandler().Actions()
	assert.Len(t, actions, 66)
	for _, a := range []string{"CreateIssue", "ListIssues", "BatchUpdateIssues", "CompleteCycle", "TagResource", "TestWebhook", "ListWebhookDeliveries"} {
		assert.Contains(t, actions, a)
	}
}

func TestExtractAction(t *testing.T) {
	assert.Equal(t, "ListIssues", handlers.ExtractAction(handlers.TargetPrefix+"ListIssues"))
	assert.Equal(t, "", handlers.ExtractAction("SomethingElse.ListIssues"))
	assert.Equal(t, "", handlers.ExtractAction(""))
	assert.Equal(t, "", handlers.ExtractAction(handlers.TargetPrefix))
}
