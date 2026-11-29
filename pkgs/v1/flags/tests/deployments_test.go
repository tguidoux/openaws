package tests

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

func TestDeployment_AllAtOnceBakesThenCompletes(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	d, err := f.e.StartDeployment(f.ctx, f.app.Id, f.env.Id, flags.StartDeploymentInput{
		DeploymentStrategyId: flags.StrategyAllAtOnce, ConfigurationProfileId: f.profile.Id, ConfigurationVersion: "1",
	})
	require.NoError(t, err)
	assert.Equal(t, flags.DeploymentBaking, d.State)
	assert.Equal(t, 100.0, d.PercentageComplete)

	env, err := f.e.GetEnvironment(f.app.Id, f.env.Id)
	require.NoError(t, err)
	assert.Equal(t, flags.EnvDeploying, env.State)

	_, err = f.e.StartDeployment(f.ctx, f.app.Id, f.env.Id, flags.StartDeploymentInput{
		DeploymentStrategyId: flags.StrategyAllAtOnce, ConfigurationProfileId: f.profile.Id, ConfigurationVersion: "1",
	})
	assert.Equal(t, flags.CodeConflict, codeOf(err), "one deployment per environment")

	f.clock.Advance(11 * time.Minute)
	require.NoError(t, f.e.Tick())
	d, err = f.e.GetDeployment(f.app.Id, f.env.Id, d.DeploymentNumber)
	require.NoError(t, err)
	assert.Equal(t, flags.DeploymentComplete, d.State)
	assert.NotNil(t, d.CompletedAt)
	env, _ = f.e.GetEnvironment(f.app.Id, f.env.Id)
	assert.Equal(t, flags.EnvReadyForDeployment, env.State)
}

func TestDeployment_LinearGrowth(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	f.createVersion(t, checkoutDoc)
	_, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 1, "", "")
	require.NoError(t, err)

	dur, growth, bake := 10, 25.0, 0
	s, err := f.e.CreateDeploymentStrategy(f.ctx, flags.StrategyInput{
		Name: "quarters", DeploymentDurationInMinutes: &dur, GrowthFactor: &growth, FinalBakeTimeInMinutes: &bake,
	})
	require.NoError(t, err)
	d, err := f.e.StartDeployment(f.ctx, f.app.Id, f.env.Id, flags.StartDeploymentInput{
		DeploymentStrategyId: s.Id, ConfigurationProfileId: f.profile.Id, ConfigurationVersion: "2",
	})
	require.NoError(t, err)
	assert.Equal(t, 25.0, d.PercentageComplete)

	f.clock.Advance(5 * time.Minute)
	require.NoError(t, f.e.Tick())
	st, err := f.e.GetDeployedState(f.app.Id, f.env.Id, f.profile.Id)
	require.NoError(t, err)
	assert.Equal(t, 75.0, st.PercentageComplete)
	assert.Equal(t, 1, st.StableVersion)
	assert.Equal(t, 2, st.TargetVersion)

	f.clock.Advance(5 * time.Minute)
	require.NoError(t, f.e.Tick())
	st, _ = f.e.GetDeployedState(f.app.Id, f.env.Id, f.profile.Id)
	assert.Equal(t, 2, st.StableVersion)
	assert.Equal(t, 0, st.TargetVersion)
	assert.Equal(t, flags.DeploymentComplete, st.Deployment.State)
}

func TestDeployment_StopRollsBackAndRevert(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	f.createVersion(t, checkoutDoc)
	first, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 1, "", "")
	require.NoError(t, err)
	assert.Equal(t, flags.DeploymentComplete, first.State)

	d, err := f.e.StartDeployment(f.ctx, f.app.Id, f.env.Id, flags.StartDeploymentInput{
		DeploymentStrategyId: "AppConfig.Linear20PercentEvery6Minutes", ConfigurationProfileId: f.profile.Id, ConfigurationVersion: "2",
	})
	require.NoError(t, err)
	stopped, err := f.e.StopDeployment(f.ctx, f.app.Id, f.env.Id, d.DeploymentNumber, false)
	require.NoError(t, err)
	assert.Equal(t, flags.DeploymentRolledBack, stopped.State)
	st, _ := f.e.GetDeployedState(f.app.Id, f.env.Id, f.profile.Id)
	assert.Equal(t, 1, st.StableVersion)
	assert.Equal(t, 0, st.TargetVersion)

	second, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 2, "", "")
	require.NoError(t, err)
	_, err = f.e.StopDeployment(f.ctx, f.app.Id, f.env.Id, second.DeploymentNumber, false)
	assert.Equal(t, flags.CodeBadRequest, codeOf(err), "complete deployments need AllowRevert")
	reverted, err := f.e.StopDeployment(f.ctx, f.app.Id, f.env.Id, second.DeploymentNumber, true)
	require.NoError(t, err)
	assert.Equal(t, flags.DeploymentReverted, reverted.State)
	st, _ = f.e.GetDeployedState(f.app.Id, f.env.Id, f.profile.Id)
	assert.Equal(t, 1, st.StableVersion)
}

func TestStrategies_PredefinedAreReadOnly(t *testing.T) {
	f := newFixture(t)
	page, err := f.e.ListDeploymentStrategies(0, "")
	require.NoError(t, err)
	assert.Equal(t, "AppConfig.AllAtOnce", page.Items[0].Id)
	assert.Equal(t, flags.CodeBadRequest, codeOf(f.e.DeleteDeploymentStrategy(f.ctx, flags.StrategyAllAtOnce)))
	g := 0.5
	_, err = f.e.CreateDeploymentStrategy(f.ctx, flags.StrategyInput{Name: "bad", DeploymentDurationInMinutes: new(int), GrowthFactor: &g})
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
}

func TestDataPlane_SessionReturnsStaticValuesOnce(t *testing.T) {
	f := newFixture(t)
	token, err := f.e.StartConfigurationSession("shop", "prod", "flags", 0)
	require.NoError(t, err)

	empty, err := f.e.GetLatestConfiguration(token)
	require.NoError(t, err)
	assert.Empty(t, empty.Configuration, "nothing deployed yet")

	f.createVersion(t, checkoutDoc)
	_, err = f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 0, "", "")
	require.NoError(t, err)

	got, err := f.e.GetLatestConfiguration(empty.NextPollConfigurationToken)
	require.NoError(t, err)
	assert.Equal(t, "application/json", got.ContentType)
	assert.Equal(t, 60, got.NextPollIntervalInSeconds)
	var values map[string]map[string]any
	require.NoError(t, json.Unmarshal(got.Configuration, &values))
	assert.Equal(t, map[string]any{"enabled": false}, values["checkout"], "disabled flags are reduced")
	assert.Equal(t, map[string]any{"enabled": true}, values["banner"])

	again, err := f.e.GetLatestConfiguration(got.NextPollConfigurationToken)
	require.NoError(t, err)
	assert.Empty(t, again.Configuration, "unchanged since the last poll")
}

func TestDataPlane_RejectsTamperedAndExpiredTokens(t *testing.T) {
	f := newFixture(t)
	token, err := f.e.StartConfigurationSession(f.app.Id, f.env.Id, f.profile.Id, 0)
	require.NoError(t, err)
	_, err = f.e.GetLatestConfiguration(token + "x")
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
	f.clock.Advance(25 * time.Hour)
	_, err = f.e.GetLatestConfiguration(token)
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
	_, err = f.e.StartConfigurationSession(f.app.Id, f.env.Id, f.profile.Id, 5)
	assert.Equal(t, flags.CodeBadRequest, codeOf(err))
}

func TestDataPlane_GradualDeploymentSplitsClients(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, `{"version":"1","flags":{"a":{}},"values":{"a":{"enabled":false}}}`)
	f.createVersion(t, `{"version":"1","flags":{"a":{}},"values":{"a":{"enabled":true}}}`)
	_, err := f.e.Publish(f.ctx, f.app.Id, f.env.Id, f.profile.Id, 1, "", "")
	require.NoError(t, err)
	dur, growth := 60, 50.0
	s, err := f.e.CreateDeploymentStrategy(f.ctx, flags.StrategyInput{Name: "half", DeploymentDurationInMinutes: &dur, GrowthFactor: &growth})
	require.NoError(t, err)
	_, err = f.e.StartDeployment(f.ctx, f.app.Id, f.env.Id, flags.StartDeploymentInput{
		DeploymentStrategyId: s.Id, ConfigurationProfileId: f.profile.Id, ConfigurationVersion: "2",
	})
	require.NoError(t, err)

	newVersion := 0
	const clients = 400
	for i := range clients {
		cfg, err := f.e.GetConfiguration(f.app.Id, f.env.Id, f.profile.Id, fmt.Sprintf("client-%d", i), "")
		require.NoError(t, err)
		if cfg.ConfigurationVersion == "2" {
			newVersion++
		}
	}
	assert.InDelta(t, clients/2, newVersion, clients*0.1, "about half the clients get the new version")
}
