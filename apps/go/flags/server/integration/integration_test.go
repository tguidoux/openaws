package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/appconfig"
	"github.com/aws/aws-sdk-go-v2/service/appconfig/types"
	"github.com/aws/aws-sdk-go-v2/service/appconfigdata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

const flagsDoc = `{
  "version": "1",
  "flags": {
    "checkout": {
      "name": "New checkout",
      "_openflags": {"rules": [{"id": "beta", "type": "force", "condition": {"plan": "beta"}, "value": {"enabled": true}}]}
    }
  },
  "values": {"checkout": {"enabled": false}}
}`

type ids struct{ app, env, profile string }

func setup(t *testing.T, s *Server) ids {
	t.Helper()
	ctx := context.Background()
	app, err := s.AppConfig.CreateApplication(ctx, &appconfig.CreateApplicationInput{Name: aws.String("shop"),
		Tags: map[string]string{"team": "web"}})
	require.NoError(t, err)
	env, err := s.AppConfig.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: app.Id, Name: aws.String("prod")})
	require.NoError(t, err)
	assert.Equal(t, types.EnvironmentStateReadyForDeployment, env.State)
	p, err := s.AppConfig.CreateConfigurationProfile(ctx, &appconfig.CreateConfigurationProfileInput{
		ApplicationId: app.Id, Name: aws.String("flags"), LocationUri: aws.String("hosted"),
		Type: aws.String("AWS.AppConfig.FeatureFlags"),
	})
	require.NoError(t, err)
	return ids{app: *app.Id, env: *env.Id, profile: *p.Id}
}

func TestAppConfigSDK_FullLifecycle(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()
	id := setup(t, s)

	v, err := s.AppConfig.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile, Content: []byte(flagsDoc),
		ContentType: aws.String("application/json"), Description: aws.String("first"), VersionLabel: aws.String("v1.0"),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), v.VersionNumber)
	assert.Equal(t, "first", aws.ToString(v.Description))
	assert.JSONEq(t, flagsDoc, string(v.Content))

	got, err := s.AppConfig.GetHostedConfigurationVersion(ctx, &appconfig.GetHostedConfigurationVersionInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile, VersionNumber: aws.Int32(1)})
	require.NoError(t, err)
	assert.Equal(t, "v1.0", aws.ToString(got.VersionLabel))

	versions, err := s.AppConfig.ListHostedConfigurationVersions(ctx, &appconfig.ListHostedConfigurationVersionsInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile})
	require.NoError(t, err)
	require.Len(t, versions.Items, 1)

	_, err = s.AppConfig.ValidateConfiguration(ctx, &appconfig.ValidateConfigurationInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile, ConfigurationVersion: aws.String("1")})
	require.NoError(t, err)

	d, err := s.AppConfig.StartDeployment(ctx, &appconfig.StartDeploymentInput{
		ApplicationId: &id.app, EnvironmentId: &id.env, ConfigurationProfileId: &id.profile,
		ConfigurationVersion: aws.String("1"), DeploymentStrategyId: aws.String(flags.StrategyInstant)})
	require.NoError(t, err)
	assert.Equal(t, types.DeploymentStateComplete, d.State)
	assert.NotNil(t, d.StartedAt)

	list, err := s.AppConfig.ListDeployments(ctx, &appconfig.ListDeploymentsInput{ApplicationId: &id.app, EnvironmentId: &id.env})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.Equal(t, float32(100), aws.ToFloat32(list.Items[0].PercentageComplete))

	arn := s.Engine.ApplicationArn(id.app)
	tags, err := s.AppConfig.ListTagsForResource(ctx, &appconfig.ListTagsForResourceInput{ResourceArn: &arn})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web"}, tags.Tags)
	_, err = s.AppConfig.UntagResource(ctx, &appconfig.UntagResourceInput{ResourceArn: &arn, TagKeys: []string{"team"}})
	require.NoError(t, err)

	strategies, err := s.AppConfig.ListDeploymentStrategies(ctx, &appconfig.ListDeploymentStrategiesInput{})
	require.NoError(t, err)
	assert.Equal(t, "AppConfig.AllAtOnce", aws.ToString(strategies.Items[0].Id))
}

func TestAppConfigSDK_ErrorsAreTyped(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()
	id := setup(t, s)

	_, err := s.AppConfig.GetApplication(ctx, &appconfig.GetApplicationInput{ApplicationId: aws.String("missing")})
	var notFound *types.ResourceNotFoundException
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, "Application", aws.ToString(notFound.ResourceName))

	_, err = s.AppConfig.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile, Content: []byte(`{"version":"1","flags":{"a":{}},"values":{"a":{}}}`),
		ContentType: aws.String("application/json")})
	var bad *types.BadRequestException
	require.ErrorAs(t, err, &bad)
	assert.Equal(t, types.BadRequestReasonInvalidConfiguration, bad.Reason)

	_, err = s.AppConfig.DeleteApplication(ctx, &appconfig.DeleteApplicationInput{ApplicationId: &id.app})
	var conflict *types.ConflictException
	require.ErrorAs(t, err, &conflict)
}

func TestAppConfigDataSDK_Polling(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()
	id := setup(t, s)
	_, err := s.AppConfig.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile, Content: []byte(flagsDoc), ContentType: aws.String("application/json")})
	require.NoError(t, err)
	_, err = s.AppConfig.StartDeployment(ctx, &appconfig.StartDeploymentInput{
		ApplicationId: &id.app, EnvironmentId: &id.env, ConfigurationProfileId: &id.profile,
		ConfigurationVersion: aws.String("1"), DeploymentStrategyId: aws.String(flags.StrategyInstant)})
	require.NoError(t, err)

	session, err := s.Data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
		ApplicationIdentifier: aws.String("shop"), EnvironmentIdentifier: aws.String("prod"),
		ConfigurationProfileIdentifier: aws.String("flags")})
	require.NoError(t, err)
	first, err := s.Data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: session.InitialConfigurationToken})
	require.NoError(t, err)
	assert.JSONEq(t, `{"checkout":{"enabled":false}}`, string(first.Configuration))
	assert.Equal(t, int32(15), first.NextPollIntervalInSeconds)

	second, err := s.Data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: first.NextPollConfigurationToken})
	require.NoError(t, err)
	assert.Empty(t, second.Configuration, "no change since the previous poll")
}

func TestUnsignedRequestsAreRejected(t *testing.T) {
	s := NewServer(t)
	resp, err := http.Get(s.URL + "/applications")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Equal(t, "MissingAuthenticationTokenException", resp.Header.Get("X-Amzn-ErrorType"))
}

func TestSDKKeyEndpoints(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()
	id := setup(t, s)
	_, err := s.AppConfig.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: &id.app, ConfigurationProfileId: &id.profile, Content: []byte(flagsDoc), ContentType: aws.String("application/json")})
	require.NoError(t, err)
	_, err = s.Engine.Publish(ctx, id.app, id.env, id.profile, 1, "", "")
	require.NoError(t, err)
	_, key, err := s.Engine.CreateSDKKey(ctx, id.app, id.env, id.profile, "test")
	require.NoError(t, err)

	req, _ := http.NewRequest(http.MethodGet, s.URL+"/openflags/v1/sdk/"+key, nil)
	req.Header.Set("Origin", "https://app.example.com")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, "*", resp.Header.Get("Access-Control-Allow-Origin"))
	var payload struct {
		Features map[string]struct {
			DefaultValue any              `json:"defaultValue"`
			Rules        []map[string]any `json:"rules"`
		} `json:"features"`
	}
	require.NoError(t, json.Unmarshal(body, &payload))
	assert.Equal(t, false, payload.Features["checkout"].DefaultValue)
	assert.Equal(t, true, payload.Features["checkout"].Rules[0]["force"])

	req, _ = http.NewRequest(http.MethodGet, s.URL+"/openflags/v1/sdk/"+key, nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusNotModified, resp.StatusCode)

	resp, err = http.Post(s.URL+"/openflags/v1/sdk/"+key+"/evaluate", "application/json",
		bytes.NewReader([]byte(`{"attributes":{"id":"u1","plan":"beta"}}`)))
	require.NoError(t, err)
	var res flags.EvaluationResult
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&res))
	resp.Body.Close()
	assert.True(t, res.Flags["checkout"].Enabled)

	resp, err = http.Get(s.URL + "/api/features/" + key)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, "GrowthBook SDK path is exempt from SigV4")

	resp, err = http.Get(s.URL + "/openflags/v1/sdk/sdk-invalid")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}
