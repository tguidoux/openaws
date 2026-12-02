package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

func TestCodedeployResourceMapper(t *testing.T) {
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	app, err := engine.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop", Tags: map[string]string{"team": "web"}})
	require.NoError(t, err)
	mapper := resourceMapper(engine)
	appARN := "arn:aws:codedeploy:us-east-1:123456789012:application:shop"

	for _, tc := range []struct {
		body, action string
		resources    []string
	}{
		{`{"ApplicationName":"x","Tags":{"env":"dev"}}`, "CreateApplication",
			[]string{"arn:aws:codedeploy:us-east-1:123456789012:application:x"}},
		{`{"ApplicationName":"shop"}`, "GetApplication", []string{appARN}},
		{`{"ApplicationName":"shop","DeploymentGroupName":"web"}`, "CreateDeploymentGroup", []string{appARN + ":deploymentgroup:web"}},
		{`{"DeploymentConfigName":"CodeDeployDefault.AllAtOnce"}`, "GetDeploymentConfig",
			[]string{"arn:aws:codedeploy:us-east-1:123456789012:deploymentconfig:CodeDeployDefault.AllAtOnce"}},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		r.Header.Set("X-Amz-Target", "OpenCodeDeploy."+tc.action)
		target, err := mapper(r, []byte(tc.body))
		require.NoError(t, err, tc.action)
		require.NotNil(t, target, tc.action)
		assert.Equal(t, tc.action, target.Action, tc.action)
		var got []string
		for _, res := range target.Resources {
			got = append(got, res.ARN)
		}
		assert.Equal(t, tc.resources, got, tc.action)
	}

	// Tags of the mapped application resource are exposed as aws:ResourceTag.
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"ApplicationName":"shop"}`))
	r.Header.Set("X-Amz-Target", "OpenCodeDeploy.GetApplication")
	target, err := mapper(r, []byte(`{"ApplicationName":"shop"}`))
	require.NoError(t, err)
	require.NotNil(t, target)
	require.NotEmpty(t, target.Resources)
	assert.Equal(t, map[string]string{"team": "web"}, target.Resources[0].Tags)

	// The AWS SDK target prefix maps to the same action.
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"applicationName":"shop"}`))
	r.Header.Set("X-Amz-Target", "CodeDeploy_20141006.GetApplication")
	target, err = mapper(r, []byte(`{"applicationName":"shop"}`))
	require.NoError(t, err)
	require.NotNil(t, target)
	assert.Equal(t, "GetApplication", target.Action)
	require.Len(t, target.Resources, 1)
	assert.Equal(t, appARN, target.Resources[0].ARN)

	// Requests without the target header are not API calls.
	target, err = mapper(httptest.NewRequest(http.MethodGet, "/nope", nil), nil)
	require.NoError(t, err)
	assert.Nil(t, target)

	_ = app
	_ = http.MethodPost
}

func TestResourceMapperMatchesHandlerDecoding(t *testing.T) {
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	mapper := resourceMapper(engine)
	allowed := "arn:aws:codedeploy:us-east-1:123456789012:application:aoostar-x:deploymentgroup:aoostar"

	mapJSON := func(action, body string) *iamauth.Target {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("X-Amz-Target", "CodeDeploy_20141006."+action)
		target, err := mapper(r, []byte(body))
		require.NoError(t, err)
		require.NotNil(t, target)
		return target
	}

	// A ResourceArn decoy does not decide what CreateDeployment is authorized on.
	target := mapJSON("CreateDeployment", `{"resourceArn":"`+allowed+`","applicationName":"victim","deploymentGroupName":"prod"}`)
	require.Len(t, target.Resources, 1)
	assert.Equal(t, "arn:aws:codedeploy:us-east-1:123456789012:application:victim:deploymentgroup:prod", target.Resources[0].ARN)

	// Members differing only in case are not mapped (the handler rejects them).
	target = mapJSON("CreateDeployment", `{"ApplicationName":"aoostar-x","DeploymentGroupName":"aoostar","applicationname":"victim","deploymentgroupname":"prod"}`)
	assert.Empty(t, target.Resources)

	h := handlers.NewHandler(engine, logger.New("test", logger.UncontextualLoggerType))
	_, apiErr := h.Handle(context.Background(), "CreateApplication", []byte(`{"applicationName":"a","ApplicationName":"b"}`))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Status)

	// Exact duplicate keys in CBOR are rejected before mapping.
	dup := []byte{0xa2, 0x6f}
	dup = append(dup, []byte("applicationName")...)
	dup = append(dup, 0x61, 'a', 0x6f)
	dup = append(dup, []byte("applicationName")...)
	dup = append(dup, 0x61, 'b')
	_, err = handlers.ToJSON(handlers.ProtocolCBOR, dup)
	assert.Error(t, err)
}
