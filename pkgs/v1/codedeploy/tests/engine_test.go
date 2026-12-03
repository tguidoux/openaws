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
	assert.Equal(t, codedeploy.OutdatedInstancesUpdate, group.OutdatedInstancesStrategy)

	enabled := true
	group, err = e.UpdateDeploymentGroup("shop", "prod", &codedeploy.GroupInput{
		OutdatedInstancesStrategy: codedeploy.OutdatedInstancesIgnore, TerminationHookEnabled: &enabled,
	})
	require.NoError(t, err)
	assert.Equal(t, codedeploy.OutdatedInstancesIgnore, group.OutdatedInstancesStrategy)
	assert.True(t, group.TerminationHookEnabled)

	_, err = e.UpdateDeploymentGroup("shop", "prod", &codedeploy.GroupInput{OutdatedInstancesStrategy: "SOMETIMES"})
	assert.Error(t, err)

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

// newGatedGroup creates application "shop" and group "prod" with external
// lifecycle hooks, a hook timeout, an optional approval gate and rollback on
// failure.
func newGatedGroup(t *testing.T, e *codedeploy.Engine, approval bool) {
	t.Helper()
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	in := codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		AutoRollbackConfiguration: &codedeploy.AutoRollbackConfiguration{
			Enabled: true, Events: []string{codedeploy.RollbackOnFailure},
		},
		Tags: codedeploy.Tags{codedeploy.TagLifecycleMode: codedeploy.LifecycleExternal, codedeploy.TagHookTimeout: "60"},
	}
	if approval {
		in.BlueGreenDeploymentConfiguration = &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop, WaitTimeInMinutes: 10},
		}
	}
	_, err = e.CreateDeploymentGroup(in)
	require.NoError(t, err)
}

func deployString(t *testing.T, e *codedeploy.Engine, content string) *codedeploy.Deployment {
	t.Helper()
	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: content}},
	})
	require.NoError(t, err)
	return d
}

// succeedAll reports every lifecycle event of the deployment's only instance.
func succeedAll(t *testing.T, e *codedeploy.Engine, deploymentID string) {
	t.Helper()
	instances, err := e.ListDeploymentInstances(deploymentID)
	require.NoError(t, err)
	for _, ev := range instances[0].LifecycleEvents {
		_, err := e.PutLifecycleEventHookExecution(deploymentID,
			codedeploy.HookExecutionID(instances[0].InstanceId, ev.LifecycleEventName), codedeploy.EventSucceeded, "")
		require.NoError(t, err, ev.LifecycleEventName)
	}
}

func TestExternalHooksWaitForReports(t *testing.T) {
	e, clock := newEngine(t)
	newGatedGroup(t, e, false)
	d := deployString(t, e, "v1")
	assert.Equal(t, codedeploy.DeploymentInProgress, d.Status)

	// The ticker does not simulate external events.
	for range 10 {
		*clock = clock.Add(time.Second)
		require.NoError(t, e.Tick())
	}
	got, err := e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, got.Status)

	// Only the event in progress can be reported.
	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	_, err = e.PutLifecycleEvent(d.DeploymentId, instances[0].InstanceId, codedeploy.EventInstall, codedeploy.EventSucceeded, "")
	assert.Equal(t, codedeploy.CodeBadRequest, codedeploy.AsError(err).Code)

	succeedAll(t, e, d.DeploymentId)
	got, err = e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentSucceeded, got.Status)
}

func TestExternalHookTimeoutFailsDeployment(t *testing.T) {
	e, clock := newEngine(t)
	newGatedGroup(t, e, false)
	d := deployString(t, e, "v1")

	*clock = clock.Add(61 * time.Second)
	require.NoError(t, e.Tick())
	got, err := e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentFailed, got.Status)
	require.NotNil(t, got.ErrorInformation)
	assert.Contains(t, got.ErrorInformation.Message, "ApplicationStop")
	// No previous successful revision: nothing to roll back to.
	require.NotNil(t, got.RollbackInfo)
	assert.Empty(t, got.RollbackInfo.RollbackDeploymentId)
}

func TestApprovalGate(t *testing.T) {
	e, clock := newEngine(t)
	newGatedGroup(t, e, true)

	d := deployString(t, e, "v1")
	assert.Equal(t, codedeploy.DeploymentReady, d.Status)
	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.InstancePending, instances[0].Status)

	_, err = e.ContinueDeployment(d.DeploymentId, "TERMINATION_WAIT", "")
	assert.Equal(t, codedeploy.CodeBadRequest, codedeploy.AsError(err).Code)

	started, err := e.ContinueDeployment(d.DeploymentId, "", "")
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, started.Status)
	assert.NotNil(t, started.StartTime)

	// A second deployment is not approved in time and stops.
	d2 := deployString(t, e, "v2")
	*clock = clock.Add(11 * time.Minute)
	require.NoError(t, e.Tick())
	got, err := e.GetDeployment(d2.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentStopped, got.Status)
	assert.Contains(t, got.StatusReason, "timed out")
	_, err = e.ContinueDeployment(d2.DeploymentId, "", "")
	assert.Equal(t, codedeploy.CodeNotReady, codedeploy.AsError(err).Code)

	// A third one is rejected (stopped before approval).
	d3 := deployString(t, e, "v3")
	rejected, err := e.StopDeployment(d3.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentStopped, rejected.Status)
	assert.Contains(t, rejected.StatusReason, "rejected")
}

func TestAutoRollbackOnFailure(t *testing.T) {
	e, _ := newEngine(t)
	newGatedGroup(t, e, true)

	good := deployString(t, e, "v1")
	_, err := e.ContinueDeployment(good.DeploymentId, "", "")
	require.NoError(t, err)
	succeedAll(t, e, good.DeploymentId)

	bad := deployString(t, e, "v2")
	_, err = e.ContinueDeployment(bad.DeploymentId, "", "")
	require.NoError(t, err)
	instances, err := e.ListDeploymentInstances(bad.DeploymentId)
	require.NoError(t, err)
	_, err = e.PutLifecycleEventHookExecution(bad.DeploymentId,
		codedeploy.HookExecutionID(instances[0].InstanceId, codedeploy.EventApplicationStop), codedeploy.EventFailed, "boom")
	require.NoError(t, err)

	failed, err := e.GetDeployment(bad.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentFailed, failed.Status)
	require.NotNil(t, failed.RollbackInfo)
	require.NotEmpty(t, failed.RollbackInfo.RollbackDeploymentId)

	// The rollback skips the approval gate and redeploys the last good revision.
	rb, err := e.GetDeployment(failed.RollbackInfo.RollbackDeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, rb.Status)
	assert.Equal(t, codedeploy.CreatorRollback, rb.Creator)
	assert.Equal(t, "v1", rb.Revision.String.Content)
	require.NotNil(t, rb.RollbackInfo)
	assert.Equal(t, bad.DeploymentId, rb.RollbackInfo.RollbackTriggeringDeploymentId)

	// A failed rollback does not roll back again.
	rbInstances, err := e.ListDeploymentInstances(rb.DeploymentId)
	require.NoError(t, err)
	_, err = e.PutLifecycleEventHookExecution(rb.DeploymentId,
		codedeploy.HookExecutionID(rbInstances[0].InstanceId, codedeploy.EventApplicationStop), codedeploy.EventFailed, "boom")
	require.NoError(t, err)
	rb, err = e.GetDeployment(rb.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentFailed, rb.Status)
	assert.Equal(t, bad.DeploymentId, rb.RollbackInfo.RollbackTriggeringDeploymentId)
	assert.Empty(t, rb.RollbackInfo.RollbackDeploymentId)
}

func TestInvalidReadyOptionRejected(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: "WAIT_FOREVER"},
		},
	})
	assert.Equal(t, codedeploy.CodeBadRequest, codedeploy.AsError(err).Code)
}

func TestDeploymentGroupTags(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod", Tags: codedeploy.Tags{"team": "web"},
	})
	require.NoError(t, err)
	arn := e.GroupArn("shop", "prod")
	tags, err := e.ListTagsForResource(arn)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web"}, tags)
	require.NoError(t, e.TagResource(arn, map[string]string{"env": "prod"}))
	tags, err = e.ListTagsForResource(arn)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "web", "env": "prod"}, tags)
}

func TestStopOnRequestRollback(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		AutoRollbackConfiguration: &codedeploy.AutoRollbackConfiguration{
			Enabled: true, Events: []string{codedeploy.RollbackOnStopOnRequest},
		},
		Tags: codedeploy.Tags{codedeploy.TagLifecycleMode: codedeploy.LifecycleExternal},
	})
	require.NoError(t, err)
	good := deployString(t, e, "v1")
	succeedAll(t, e, good.DeploymentId)

	bad := deployString(t, e, "v2")
	stopped, err := e.StopDeployment(bad.DeploymentId)
	require.NoError(t, err)
	require.NotNil(t, stopped.RollbackInfo)
	rb, err := e.GetDeployment(stopped.RollbackInfo.RollbackDeploymentId)
	require.NoError(t, err)
	assert.Equal(t, "v1", rb.Revision.String.Content)
}

func TestFailureOnlyRollbackIgnoresStop(t *testing.T) {
	e, _ := newEngine(t)
	newGatedGroup(t, e, false) // DEPLOYMENT_FAILURE only
	good := deployString(t, e, "v1")
	succeedAll(t, e, good.DeploymentId)
	bad := deployString(t, e, "v2")
	stopped, err := e.StopDeployment(bad.DeploymentId)
	require.NoError(t, err)
	assert.Nil(t, stopped.RollbackInfo)
}

func TestApprovalWithoutWaitLimitNeverExpires(t *testing.T) {
	e, clock := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop},
		},
	})
	require.NoError(t, err)
	d := deployString(t, e, "v1")
	*clock = clock.Add(72 * time.Hour)
	require.NoError(t, e.Tick())
	got, err := e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentReady, got.Status)
}

func TestHookTimeoutResetsPerEvent(t *testing.T) {
	e, clock := newEngine(t)
	newGatedGroup(t, e, false) // 60 s hook timeout
	d := deployString(t, e, "v1")
	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	*clock = clock.Add(50 * time.Second)
	_, err = e.PutLifecycleEventHookExecution(d.DeploymentId,
		codedeploy.HookExecutionID(instances[0].InstanceId, codedeploy.EventApplicationStop), codedeploy.EventSucceeded, "")
	require.NoError(t, err)
	*clock = clock.Add(50 * time.Second)
	require.NoError(t, e.Tick())
	got, err := e.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, got.Status)
}

func TestReportOnFinishedDeploymentRejected(t *testing.T) {
	e, _ := newEngine(t)
	newGatedGroup(t, e, false)
	d := deployString(t, e, "v1")
	succeedAll(t, e, d.DeploymentId)
	instances, err := e.ListDeploymentInstances(d.DeploymentId)
	require.NoError(t, err)
	_, err = e.PutLifecycleEvent(d.DeploymentId, instances[0].InstanceId, codedeploy.EventValidateService, codedeploy.EventSucceeded, "")
	assert.Equal(t, codedeploy.CodeAlreadyCompleted, codedeploy.AsError(err).Code)
}

func TestHookExecutionIDWithSlashInInstanceID(t *testing.T) {
	e, _ := newEngine(t)
	newGatedGroup(t, e, false)
	d := deployString(t, e, "v1")
	_, err := e.PutLifecycleEventHookExecution(d.DeploymentId, "/ApplicationStop", codedeploy.EventSucceeded, "")
	assert.Equal(t, codedeploy.CodeInvalidHookExecutionID, codedeploy.AsError(err).Code)
	_, err = e.PutLifecycleEventHookExecution(d.DeploymentId, "a/b/ApplicationStop", codedeploy.EventSucceeded, "")
	assert.Equal(t, codedeploy.CodeInstanceNotFound, codedeploy.AsError(err).Code, "split on the last slash")
}

// TestTickResumesAfterRestart checks the active-deployment index is rebuilt
// from storage, so in-progress deployments keep advancing after a restart.
func TestTickResumesAfterRestart(t *testing.T) {
	store := memory.New()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	opts := codedeploy.Options{Region: "us-east-1", AccountID: "123456789012", Now: func() time.Time { return now }}
	e, err := codedeploy.New(store, opts)
	require.NoError(t, err)
	_, err = e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{ApplicationName: "shop", DeploymentGroupName: "prod"})
	require.NoError(t, err)
	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "v1"}},
	})
	require.NoError(t, err)

	restarted, err := codedeploy.New(store, opts)
	require.NoError(t, err)
	for range 7 {
		now = now.Add(time.Second)
		require.NoError(t, restarted.Tick())
	}
	got, err := restarted.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentSucceeded, got.Status)
}

func TestApprovalAuditTrail(t *testing.T) {
	e, clock := newEngine(t)
	newGatedGroup(t, e, true)
	alice := "arn:aws:iam::123456789012:user/alice"

	// Manual approval records the approver.
	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod", Caller: "arn:aws:iam::123456789012:role/ci",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "v1"}},
	})
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentReady, d.Status)
	assert.Equal(t, "arn:aws:iam::123456789012:role/ci", d.CreatedBy)
	require.NotNil(t, d.ReadyUntil)
	assert.Equal(t, clock.Add(10*time.Minute), d.ReadyUntil.Time)
	assert.Empty(t, d.ApprovalMode)

	started, err := e.ContinueDeployment(d.DeploymentId, "", alice)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.ApprovalManual, started.ApprovalMode)
	assert.Equal(t, alice, started.ApprovedBy)
	assert.Nil(t, started.ReadyUntil)
}

func TestAutoApproveDeploymentInGatedGroup(t *testing.T) {
	e, _ := newEngine(t)
	newGatedGroup(t, e, true)
	d, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod", AutoApprove: true, Caller: "deployer",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "v1"}},
	})
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, d.Status, "auto-approved deployments skip Ready")
	assert.NotNil(t, d.StartTime)
	assert.Nil(t, d.ReadyUntil)
	assert.Equal(t, codedeploy.ApprovalAutoDeployment, d.ApprovalMode)
	assert.Equal(t, "deployer", d.ApprovedBy)

	waiting, err := e.ListDeploymentsAwaitingApproval()
	require.NoError(t, err)
	assert.Empty(t, waiting)
}

func TestAutoApproveGroup(t *testing.T) {
	e, _ := newEngine(t)
	_, err := e.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = e.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionContinue},
		},
	})
	require.NoError(t, err)
	d := deployString(t, e, "v1")
	assert.Equal(t, codedeploy.DeploymentInProgress, d.Status)
	assert.Equal(t, codedeploy.ApprovalAutoGroup, d.ApprovalMode)
	assert.Empty(t, d.ApprovedBy)

	// Switching the group to "require approval" gates the next deployment.
	_, err = e.UpdateDeploymentGroup("shop", "prod", &codedeploy.GroupInput{
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop},
		},
	})
	require.NoError(t, err)
	d2 := deployString(t, e, "v2")
	assert.Equal(t, codedeploy.DeploymentReady, d2.Status)
	assert.Nil(t, d2.ReadyUntil, "a wait of 0 has no limit")
}

func TestRollbackUnaffectedByApproval(t *testing.T) {
	e, _ := newEngine(t)
	newGatedGroup(t, e, true)
	good := deployString(t, e, "v1")
	_, err := e.ContinueDeployment(good.DeploymentId, "", "approver")
	require.NoError(t, err)
	succeedAll(t, e, good.DeploymentId)

	bad, err := e.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod", AutoApprove: true, Caller: "deployer",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "v2"}},
	})
	require.NoError(t, err)
	instances, err := e.ListDeploymentInstances(bad.DeploymentId)
	require.NoError(t, err)
	_, err = e.PutLifecycleEventHookExecution(bad.DeploymentId,
		codedeploy.HookExecutionID(instances[0].InstanceId, codedeploy.EventApplicationStop), codedeploy.EventFailed, "boom")
	require.NoError(t, err)
	failed, err := e.GetDeployment(bad.DeploymentId)
	require.NoError(t, err)
	require.NotEmpty(t, failed.RollbackInfo.RollbackDeploymentId)

	rb, err := e.GetDeployment(failed.RollbackInfo.RollbackDeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, rb.Status, "rollbacks skip the approval gate")
	assert.Equal(t, codedeploy.CreatorRollback, rb.Creator)
	assert.Empty(t, rb.ApprovalMode)
	assert.Empty(t, rb.ApprovedBy)
	assert.Empty(t, rb.CreatedBy)
}

func TestListDeploymentsAwaitingApproval(t *testing.T) {
	e, clock := newEngine(t)
	newGatedGroup(t, e, true)
	first := deployString(t, e, "v1")
	*clock = clock.Add(time.Minute)
	second := deployString(t, e, "v2")
	running := deployString(t, e, "v3")
	_, err := e.ContinueDeployment(running.DeploymentId, "", "")
	require.NoError(t, err)

	waiting, err := e.ListDeploymentsAwaitingApproval()
	require.NoError(t, err)
	require.Len(t, waiting, 2)
	assert.Equal(t, first.DeploymentId, waiting[0].DeploymentId, "the one stopping soonest comes first")
	assert.Equal(t, second.DeploymentId, waiting[1].DeploymentId)

	_, err = e.StopDeployment(first.DeploymentId)
	require.NoError(t, err)
	waiting, err = e.ListDeploymentsAwaitingApproval()
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	assert.Equal(t, second.DeploymentId, waiting[0].DeploymentId)
}
