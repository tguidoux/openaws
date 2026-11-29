package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/flags/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

func TestFlagsResourceMapper(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine, err := flags.New(memory.New(), flags.Options{Region: "us-east-1", AccountID: "123456789012", Secret: []byte("s")})
	require.NoError(t, err)
	app, err := engine.CreateApplication(context.Background(), "shop", "", map[string]string{"team": "web"})
	require.NoError(t, err)
	mapper := flagsResourceMapper(handlers.NewHandler(engine, log, handlers.Options{}), engine)
	appARN := "arn:aws:appconfig:us-east-1:123456789012:application/" + app.Id

	for _, tc := range []struct {
		method, path, body, action string
		resources                  []string
	}{
		{"POST", "/applications", `{"Name":"x","Tags":{"env":"dev"}}`, "CreateApplication", nil},
		{"GET", "/applications/" + app.Id, "", "GetApplication", []string{appARN}},
		{"GET", "/applications/" + app.Id + "/environments/e1", "", "GetEnvironment", []string{appARN + "/environment/e1"}},
		{"POST", "/applications/" + app.Id + "/environments/e1/deployments", `{"ConfigurationProfileId":"p1","DeploymentStrategyId":"s1"}`,
			"StartDeployment", []string{appARN + "/environment/e1", appARN + "/configurationprofile/p1",
				"arn:aws:appconfig:us-east-1:123456789012:deploymentstrategy/s1"}},
		{"PUT", "/openflags/v1/applications/shop/profiles/p1/flags/checkout", "{}", "PutFlag", []string{appARN + "/configurationprofile/p1"}},
		{"POST", "/configurationsessions", `{"ApplicationIdentifier":"shop","EnvironmentIdentifier":"e1","ConfigurationProfileIdentifier":"p1"}`,
			"StartConfigurationSession", []string{appARN + "/environment/e1/configuration/p1"}},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		target, err := mapper(r, []byte(tc.body))
		require.NoError(t, err, tc.path)
		require.NotNil(t, target, tc.path)
		assert.Equal(t, tc.action, target.Action, tc.path)
		var got []string
		for _, res := range target.Resources {
			got = append(got, res.ARN)
		}
		assert.Equal(t, tc.resources, got, tc.path)
	}

	target, err := mapper(httptest.NewRequest(http.MethodGet, "/applications/"+app.Id, nil), nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web"}, target.Resources[0].Tags)

	target, err = mapper(httptest.NewRequest(http.MethodGet, "/nope", nil), nil)
	require.NoError(t, err)
	assert.Nil(t, target, "unknown routes are left to the handler (404)")
}
