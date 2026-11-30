package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
)

// newEngine creates an engine with a controllable clock.
func newEngine(t *testing.T) (*codedeploy.Engine, *time.Time) {
	t.Helper()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e, err := codedeploy.New(memory.New(), codedeploy.Options{
		Region: "us-east-1", AccountID: "123456789012", Now: func() time.Time { return now },
	})
	require.NoError(t, err)
	return e, &now
}

func TestApplicationCRUD(t *testing.T) {
	e, _ := newEngine(t)
	app, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	assert.Equal(t, "shop", app.ApplicationName)
	assert.NotEmpty(t, app.ApplicationId)

	// Duplicate names are rejected.
	_, err = e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	assert.NotNil(t, err)
	assert.Equal(t, codedeploy.CodeNameTaken, codedeploy.AsError(err).Code)

	got, err := e.GetApplication("shop")
	require.NoError(t, err)
	assert.Equal(t, app.ApplicationId, got.ApplicationId)

	apps, err := e.ListApplications()
	require.NoError(t, err)
	assert.Len(t, apps, 1)

	desc := "new desc"
	_, err = e.UpdateApplication("shop", &desc)
	require.NoError(t, err)
	got, err = e.GetApplication("shop")
	require.NoError(t, err)
	assert.Equal(t, desc, got.Description)

	require.NoError(t, e.DeleteApplication("shop"))
	_, err = e.GetApplication("shop")
	assert.True(t, codedeploy.IsNotFound(err))
}

func TestDeploymentGroupCRUD(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)

	group, err := e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName:      "shop",
		DeploymentGroupName:  "prod",
		DeploymentConfigName: codedeploy.ConfigOneAtATime,
	})
	require.NoError(t, err)
	assert.Equal(t, codedeploy.ConfigOneAtATime, group.DeploymentConfigName)

	// Unknown config is rejected.
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "other", DeploymentConfigName: "nope",
	})
	assert.True(t, codedeploy.IsNotFound(err))

	groups, err := e.ListDeploymentGroups("shop")
	require.NoError(t, err)
	assert.Len(t, groups, 1)

	require.NoError(t, e.DeleteDeploymentGroup("shop", "prod"))
	groups, err = e.ListDeploymentGroups("shop")
	require.NoError(t, err)
	assert.Empty(t, groups)
}

func TestDeploymentLifecycle(t *testing.T) {
	e, clock := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
	})
	require.NoError(t, err)

	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName:     "shop",
		DeploymentGroupName: "prod",
		Revision:            &codedeploy.Revision{RevisionType: "AppSpecContent", AppSpecContent: &codedeploy.AppSpecContent{Content: "version: 0.0"}},
	})
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, d.Status)

	// One instance (simulated, the group has no tag filters).
	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	require.Len(t, instances, 1)
	assert.Equal(t, codedeploy.InstanceRunning, instances[0].Status)
	assert.NotEmpty(t, instances[0].LifecycleEvents)

	// Each tick completes one lifecycle event; the deployment succeeds after
	// all events complete.
	for range 7 {
		*clock = clock.Add(time.Second)
		require.NoError(t, e.Tick())
	}
	d, err = e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentSucceeded, d.Status)
	assert.NotNil(t, d.CompleteTime)

	instances, err = e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.InstanceSucceeded, instances[0].Status)
	for _, ev := range instances[0].LifecycleEvents {
		assert.Equal(t, codedeploy.EventSucceeded, ev.Status)
	}
}

func TestDeploymentFailureFailsDeployment(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
	})
	require.NoError(t, err)

	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName:     "shop",
		DeploymentGroupName: "prod",
		Revision:            &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "x"}},
	})
	require.NoError(t, err)

	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	inst := instances[0]

	_, err = e.PutLifecycleEvent(d.DeploymentId, inst.InstanceId, codedeploy.EventInstall, codedeploy.EventFailed, "script error")
	require.NoError(t, err)

	d, err = e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentFailed, d.Status)
	assert.NotNil(t, d.ErrorInformation)
}

func TestStopDeployment(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
	})
	require.NoError(t, err)

	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName:     "shop",
		DeploymentGroupName: "prod",
		Revision:            &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "x"}},
	})
	require.NoError(t, err)

	stopped, err := e.StopDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentStopped, stopped.Status)

	// Stopping a stopped deployment is rejected.
	_, err = e.StopDeployment(d.DeploymentId)
	assert.Equal(t, codedeploy.CodeBadRequest, codedeploy.AsError(err).Code)
}

func TestBatchSizeRespectsMinimumHealthyHosts(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		DeploymentConfigName: codedeploy.ConfigOneAtATime,
	})
	require.NoError(t, err)
	// Register 3 instances; the group selects all of them (empty filter).
	for _, name := range []string{"i1", "i2", "i3"} {
		_, err := e.RegisterInstance(name, map[string]string{"env": "prod"})
		require.NoError(t, err)
	}
	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName:     "shop",
		DeploymentGroupName: "prod",
		Revision:            &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "x"}},
	})
	require.NoError(t, err)

	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	require.Len(t, instances, 3)
	running := 0
	for _, i := range instances {
		if i.Status == codedeploy.InstanceRunning {
			running++
		}
	}
	// OneAtATime keeps 1 healthy: 2 instances deploy in the first batch.
	assert.Equal(t, 2, running)
}

func TestTags(t *testing.T) {
	e, _ := newEngine(t)
	app, err := e.CreateApplication(codedeploy.ApplicationInput{
		ApplicationName: "shop", Tags: map[string]string{"team": "web"},
	})
	require.NoError(t, err)
	arn := e.ApplicationArn(app.ApplicationName)

	tags, err := e.ListTagsForResource(arn)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web"}, tags)

	require.NoError(t, e.TagResource(arn, map[string]string{"env": "dev"}))
	tags, err = e.ListTagsForResource(arn)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web", "env": "dev"}, tags)

	require.NoError(t, e.UntagResource(arn, []string{"team"}))
	tags, err = e.ListTagsForResource(arn)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, tags)
}

func TestRevisions(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	rev := &codedeploy.Revision{
		RevisionType: "S3",
		S3Location:   &codedeploy.S3Location{Bucket: "b", Key: "k", BundleType: "zip"},
	}
	require.NoError(t, e.RegisterApplicationRevision("shop", nil, rev))

	info, err := e.GetApplicationRevision("shop", rev)
	require.NoError(t, err)
	assert.Equal(t, "S3", info.RevisionLocation.RevisionType)

	revisions, err := e.ListApplicationRevisions("shop")
	require.NoError(t, err)
	assert.Len(t, revisions, 1)
}

func TestDeploymentConfigs(t *testing.T) {
	e, _ := newEngine(t)
	configs, err := e.ListDeploymentConfigs()
	require.NoError(t, err)
	assert.NotEmpty(t, configs)
	found := false
	for _, c := range configs {
		if c.DeploymentConfigName == codedeploy.ConfigAllAtOnce {
			found = true
		}
	}
	assert.True(t, found, "the built-in CodeDeployDefault.AllAtOnce must be installed")

	cfg, err := e.CreateDeploymentConfig(codedeploy.ConfigInput{
		DeploymentConfigName: "custom-half",
		MinimumHealthyHosts:  &codedeploy.MinimumHealthyHosts{Type: "FLEET_PERCENT", Value: 50},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, cfg.DeploymentConfigId)

	// Built-ins cannot be deleted.
	err = e.DeleteDeploymentConfig(codedeploy.ConfigAllAtOnce)
	assert.Equal(t, codedeploy.CodeBadRequest, codedeploy.AsError(err).Code)
	require.NoError(t, e.DeleteDeploymentConfig("custom-half"))
}
