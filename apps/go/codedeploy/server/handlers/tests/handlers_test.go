package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

func newHandler(t *testing.T) *handlers.Handler {
	t.Helper()
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	return handlers.NewHandler(engine, logger.New("test", logger.UncontextualLoggerType))
}

// call dispatches an action with a JSON body and decodes the response.
func call(t *testing.T, h *handlers.Handler, action, body string) (map[string]any, *handlers.APIError) {
	t.Helper()
	resp, apiErr := h.Handle(context.Background(), action, []byte(body))
	if apiErr != nil {
		return nil, apiErr
	}
	if resp.Body == nil {
		return map[string]any{}, nil
	}
	data, err := json.Marshal(resp.Body)
	require.NoError(t, err)
	out := map[string]any{}
	require.NoError(t, json.Unmarshal(data, &out))
	return out, nil
}

func TestHandle_UnknownAction(t *testing.T) {
	resp, apiErr := newHandler(t).Handle(context.Background(), "NoSuchAction", []byte(`{}`))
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
	assert.Equal(t, "ListThings", handlers.ExtractAction(handlers.AWSTargetPrefix+"ListThings"))
	assert.Equal(t, "", handlers.ExtractAction(handlers.AWSTargetPrefix))
	assert.Equal(t, "", handlers.ExtractAction("SomethingElse.ListThings"))
	assert.Equal(t, "", handlers.ExtractAction(""))
	assert.Equal(t, "", handlers.ExtractAction(handlers.TargetPrefix))
}

func TestApplicationActions(t *testing.T) {
	h := newHandler(t)

	out, apiErr := call(t, h, "CreateApplication", `{"applicationName":"shop"}`)
	require.Nil(t, apiErr)
	assert.NotEmpty(t, out["applicationId"])

	out, apiErr = call(t, h, "GetApplication", `{"applicationName":"shop"}`)
	require.Nil(t, apiErr)
	app, _ := out["application"].(map[string]any)
	assert.Equal(t, "shop", app["applicationName"])

	out, apiErr = call(t, h, "ListApplications", `{}`)
	require.Nil(t, apiErr)
	assert.Len(t, out["applications"], 1)

	_, apiErr = call(t, h, "UpdateApplication", `{"applicationName":"shop","newDescription":"d"}`)
	require.Nil(t, apiErr)

	_, apiErr = call(t, h, "DeleteApplication", `{"applicationName":"shop"}`)
	require.Nil(t, apiErr)

	_, apiErr = call(t, h, "GetApplication", `{"applicationName":"shop"}`)
	require.NotNil(t, apiErr)
	assert.Equal(t, codedeploy.CodeNotFound, apiErr.Code)
}

func TestDeploymentActions(t *testing.T) {
	h := newHandler(t)
	_, apiErr := call(t, h, "CreateApplication", `{"applicationName":"shop"}`)
	require.Nil(t, apiErr)
	_, apiErr = call(t, h, "CreateDeploymentGroup", `{"applicationName":"shop","deploymentGroupName":"prod"}`)
	require.Nil(t, apiErr)

	out, apiErr := call(t, h, "CreateDeployment", `{"applicationName":"shop","deploymentGroupName":"prod",
		"revision":{"revisionType":"AppSpecContent","appSpecContent":{"content":"version: 0.0"}}}`)
	require.Nil(t, apiErr)
	deploymentID, _ := out["deploymentId"].(string)
	assert.NotEmpty(t, deploymentID)

	assert.Equal(t, "InProgress", deploymentStatus(t, h, deploymentID))

	out, apiErr = call(t, h, "ListDeployments", `{"applicationName":"shop","deploymentGroupName":"prod"}`)
	require.Nil(t, apiErr)
	assert.Len(t, out["deployments"], 1)

	out, apiErr = call(t, h, "BatchGetDeployments", `{"deploymentIds":["`+deploymentID+`"]}`)
	require.Nil(t, apiErr)
	assert.Len(t, out["deploymentsInfo"], 1)

	out, apiErr = call(t, h, "ListDeploymentTargets", `{"deploymentId":"`+deploymentID+`"}`)
	require.Nil(t, apiErr)
	assert.NotEmpty(t, out["targetIds"])

	_, apiErr = call(t, h, "StopDeployment", `{"deploymentId":"`+deploymentID+`"}`)
	require.Nil(t, apiErr)

	assert.Equal(t, "Stopped", deploymentStatus(t, h, deploymentID))
}

func TestTagActions(t *testing.T) {
	h := newHandler(t)
	_, apiErr := call(t, h, "CreateApplication", `{"applicationName":"shop"}`)
	require.Nil(t, apiErr)
	arn := "arn:aws:codedeploy:us-east-1:123456789012:application:shop"

	_, apiErr = call(t, h, "TagResource", `{"resourceArn":"`+arn+`","tags":{"team":"web"}}`)
	require.Nil(t, apiErr)

	out, apiErr := call(t, h, "ListTagsForResource", `{"resourceArn":"`+arn+`"}`)
	require.Nil(t, apiErr)
	assert.Equal(t, []any{map[string]any{"Key": "team", "Value": "web"}}, out["Tags"])

	// The AWS list form of tags is accepted too.
	_, apiErr = call(t, h, "TagResource", `{"resourceArn":"`+arn+`","tags":[{"Key":"env","Value":"dev"}]}`)
	require.Nil(t, apiErr)
	_, apiErr = call(t, h, "UntagResource", `{"resourceArn":"`+arn+`","tagKeys":["env"]}`)
	require.Nil(t, apiErr)

	_, apiErr = call(t, h, "UntagResource", `{"resourceArn":"`+arn+`","tagKeys":["team"]}`)
	require.Nil(t, apiErr)

	out, apiErr = call(t, h, "ListTagsForResource", `{"resourceArn":"`+arn+`"}`)
	require.Nil(t, apiErr)
	assert.Empty(t, out["Tags"])
}

func TestDeploymentConfigActions(t *testing.T) {
	h := newHandler(t)

	out, apiErr := call(t, h, "ListDeploymentConfigs", `{}`)
	require.Nil(t, apiErr)
	assert.NotEmpty(t, out["deploymentConfigsList"])

	out, apiErr = call(t, h, "CreateDeploymentConfig", `{"deploymentConfigName":"custom",
		"minimumHealthyHosts":{"type":"FLEET_PERCENT","value":50}}`)
	require.Nil(t, apiErr)
	assert.NotEmpty(t, out["deploymentConfigId"])

	out, apiErr = call(t, h, "GetDeploymentConfig", `{"deploymentConfigName":"custom"}`)
	require.Nil(t, apiErr)
	cfg, _ := out["deploymentConfigInfo"].(map[string]any)
	assert.Equal(t, "custom", cfg["deploymentConfigName"])

	_, apiErr = call(t, h, "DeleteDeploymentConfig", `{"deploymentConfigName":"custom"}`)
	require.Nil(t, apiErr)

	// Built-ins cannot be deleted.
	_, apiErr = call(t, h, "DeleteDeploymentConfig", `{"deploymentConfigName":"CodeDeployDefault.AllAtOnce"}`)
	require.NotNil(t, apiErr)
	assert.Equal(t, codedeploy.CodeBadRequest, apiErr.Code)
}

// deploymentStatus returns a deployment's status through GetDeployment.
func deploymentStatus(t *testing.T, h *handlers.Handler, deploymentID string) string {
	t.Helper()
	out, apiErr := call(t, h, "GetDeployment", `{"deploymentId":"`+deploymentID+`"}`)
	require.Nil(t, apiErr)
	info, _ := out["deploymentInfo"].(map[string]any)
	status, _ := info["status"].(string)
	return status
}

func TestApprovalAndExternalHooks(t *testing.T) {
	h := newHandler(t)
	_, apiErr := call(t, h, "CreateApplication", `{"applicationName":"shop"}`)
	require.Nil(t, apiErr)
	_, apiErr = call(t, h, "CreateDeploymentGroup", `{"applicationName":"shop","deploymentGroupName":"prod",
		"blueGreenDeploymentConfiguration":{"deploymentReadyOption":{"actionOnTimeout":"STOP_DEPLOYMENT","waitTimeInMinutes":60}},
		"tags":[{"Key":"openaws:lifecycle","Value":"external"}]}`)
	require.Nil(t, apiErr)

	out, apiErr := call(t, h, "CreateDeployment", `{"applicationName":"shop","deploymentGroupName":"prod",
		"revision":{"revisionType":"String","string":{"content":"v1"}}}`)
	require.Nil(t, apiErr)
	deploymentID, _ := out["deploymentId"].(string)
	assert.Equal(t, "Ready", deploymentStatus(t, h, deploymentID))

	// Hooks cannot be reported before approval.
	_, apiErr = call(t, h, "PutLifecycleEventHookExecutionStatus", `{"deploymentId":"`+deploymentID+`",
		"lifecycleEventHookExecutionId":"x/ApplicationStop","status":"Succeeded"}`)
	require.NotNil(t, apiErr)
	assert.Equal(t, codedeploy.CodeAlreadyCompleted, apiErr.Code)

	_, apiErr = call(t, h, "ContinueDeployment", `{"deploymentId":"`+deploymentID+`","deploymentWaitType":"READY_WAIT"}`)
	require.Nil(t, apiErr)
	assert.Equal(t, "InProgress", deploymentStatus(t, h, deploymentID))

	_, apiErr = call(t, h, "ContinueDeployment", `{"deploymentId":"`+deploymentID+`"}`)
	require.NotNil(t, apiErr)
	assert.Equal(t, codedeploy.CodeNotReady, apiErr.Code)

	out, apiErr = call(t, h, "ListDeploymentTargets", `{"deploymentId":"`+deploymentID+`"}`)
	require.Nil(t, apiErr)
	targetID := out["targetIds"].([]any)[0].(string)

	for i, event := range []string{"ApplicationStop", "DownloadBundle", "BeforeInstall", "Install", "AfterInstall", "ApplicationStart", "ValidateService"} {
		out, apiErr = call(t, h, "PutLifecycleEventHookExecutionStatus", `{"deploymentId":"`+deploymentID+`",
			"lifecycleEventHookExecutionId":"`+targetID+`/`+event+`","status":"Succeeded"}`)
		require.Nil(t, apiErr, event)
		assert.Equal(t, targetID+"/"+event, out["lifecycleEventHookExecutionId"])
		if i < 6 {
			assert.Equal(t, "InProgress", deploymentStatus(t, h, deploymentID), event)
		}
	}
	assert.Equal(t, "Succeeded", deploymentStatus(t, h, deploymentID))

	_, apiErr = call(t, h, "PutLifecycleEventHookExecutionStatus", `{"deploymentId":"`+deploymentID+`",
		"lifecycleEventHookExecutionId":"no-slash","status":"Succeeded"}`)
	require.NotNil(t, apiErr)
	assert.Equal(t, codedeploy.CodeInvalidHookExecutionID, apiErr.Code)
}
