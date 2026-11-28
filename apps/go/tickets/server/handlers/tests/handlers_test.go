package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/tickets/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

func newHandler() *handlers.Handler {
	return handlers.NewHandler(tickets.New(), logger.New("test", logger.UncontextualLoggerType))
}

func TestHandle_UnknownAction(t *testing.T) {
	resp, apiErr := newHandler().Handle(context.Background(), "NoSuchAction", []byte(`{}`))
	require.Nil(t, resp)
	require.NotNil(t, apiErr)
	assert.Equal(t, "UnknownOperationException", apiErr.Code)
	assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	assert.Contains(t, apiErr.Message, "NoSuchAction")
}

func TestHandle_UnknownActionIsJSONWireCompatible(t *testing.T) {
	// The error must marshal to the AWS JSON 1.1 error shape.
	body := handlers.ErrorBody{Type: "UnknownOperationException", Message: "x"}
	data, err := json.Marshal(body)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"__type":"UnknownOperationException"`)
}

func TestExtractAction(t *testing.T) {
	assert.Equal(t, "ListThings", handlers.ExtractAction(handlers.TargetPrefix+"ListThings"))
	assert.Equal(t, "", handlers.ExtractAction("SomethingElse.ListThings"))
	assert.Equal(t, "", handlers.ExtractAction(""))
	assert.Equal(t, "", handlers.ExtractAction(handlers.TargetPrefix))
}
