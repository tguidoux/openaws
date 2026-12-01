package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awscd "github.com/aws/aws-sdk-go-v2/service/codedeploy"
	"github.com/aws/aws-sdk-go-v2/service/codedeploy/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// newSDKClient serves the API behind the SigV4 middleware and returns an AWS
// SDK CodeDeploy client pointed at it.
func newSDKClient(t *testing.T) *awscd.Client {
	t.Helper()
	log := logger.New("sdk-test", logger.UncontextualLoggerType)
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	creds := credentials.NewMemoryCredentialStore()
	_, err = creds.Import("test", "AKIACODEDEPLOYTEST", "codedeploy-test-secret", "us-east-1", "123456789012")
	require.NoError(t, err)
	handler := handlers.NewHandler(engine, log)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handleAPIRequest(w, r, handler) })
	srv := httptest.NewServer(handlers.WithProtocol(newAuthMiddleware(creds, "us-east-1", nil, log)(api)))
	t.Cleanup(srv.Close)
	return awscd.NewFromConfig(aws.Config{
		Region:       "us-east-1",
		Credentials:  awscreds.NewStaticCredentialsProvider("AKIACODEDEPLOYTEST", "codedeploy-test-secret", ""),
		BaseEndpoint: aws.String(srv.URL),
	})
}

// TestAWSSDKApprovalAndHooks drives a gated, external-hook deployment with
// the official AWS SDK client: create, approve, report every hook, succeed.
func TestAWSSDKApprovalAndHooks(t *testing.T) {
	ctx := context.Background()
	cd := newSDKClient(t)

	_, err := cd.CreateApplication(ctx, &awscd.CreateApplicationInput{ApplicationName: aws.String("shop")})
	require.NoError(t, err)
	_, err = cd.CreateDeploymentGroup(ctx, &awscd.CreateDeploymentGroupInput{
		ApplicationName:     aws.String("shop"),
		DeploymentGroupName: aws.String("prod"),
		ServiceRoleArn:      aws.String("arn:aws:iam::123456789012:role/deploy"),
		AutoRollbackConfiguration: &types.AutoRollbackConfiguration{
			Enabled: true, Events: []types.AutoRollbackEvent{types.AutoRollbackEventDeploymentFailure},
		},
		BlueGreenDeploymentConfiguration: &types.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &types.DeploymentReadyOption{
				ActionOnTimeout: types.DeploymentReadyActionStopDeployment, WaitTimeInMinutes: 30,
			},
		},
		Tags: []types.Tag{{Key: aws.String(codedeploy.TagLifecycleMode), Value: aws.String(codedeploy.LifecycleExternal)}},
	})
	require.NoError(t, err)

	group, err := cd.GetDeploymentGroup(ctx, &awscd.GetDeploymentGroupInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"),
	})
	require.NoError(t, err)
	require.NotNil(t, group.DeploymentGroupInfo)
	assert.Equal(t, types.DeploymentReadyActionStopDeployment,
		group.DeploymentGroupInfo.BlueGreenDeploymentConfiguration.DeploymentReadyOption.ActionOnTimeout)

	created, err := cd.CreateDeployment(ctx, &awscd.CreateDeploymentInput{
		ApplicationName:     aws.String("shop"),
		DeploymentGroupName: aws.String("prod"),
		Revision: &types.RevisionLocation{
			RevisionType: types.RevisionLocationTypeString,
			String_:      &types.RawString{Content: aws.String("sha=abc")},
		},
	})
	require.NoError(t, err)
	id := created.DeploymentId

	got, err := cd.GetDeployment(ctx, &awscd.GetDeploymentInput{DeploymentId: id})
	require.NoError(t, err)
	assert.Equal(t, types.DeploymentStatusReady, got.DeploymentInfo.Status)

	_, err = cd.ContinueDeployment(ctx, &awscd.ContinueDeploymentInput{
		DeploymentId: id, DeploymentWaitType: types.DeploymentWaitTypeReadyWait,
	})
	require.NoError(t, err)

	targets, err := cd.ListDeploymentTargets(ctx, &awscd.ListDeploymentTargetsInput{DeploymentId: id})
	require.NoError(t, err)
	require.Len(t, targets.TargetIds, 1)

	target, err := cd.GetDeploymentTarget(ctx, &awscd.GetDeploymentTargetInput{DeploymentId: id, TargetId: aws.String(targets.TargetIds[0])})
	require.NoError(t, err)
	events := target.DeploymentTarget.InstanceTarget.LifecycleEvents
	require.Len(t, events, 7)
	assert.Equal(t, types.LifecycleEventStatusInProgress, events[0].Status)

	for _, ev := range events {
		_, err := cd.PutLifecycleEventHookExecutionStatus(ctx, &awscd.PutLifecycleEventHookExecutionStatusInput{
			DeploymentId:                  id,
			LifecycleEventHookExecutionId: aws.String(codedeploy.HookExecutionID(targets.TargetIds[0], *ev.LifecycleEventName)),
			Status:                        types.LifecycleEventStatusSucceeded,
		})
		require.NoError(t, err, *ev.LifecycleEventName)
	}

	got, err = cd.GetDeployment(ctx, &awscd.GetDeploymentInput{DeploymentId: id})
	require.NoError(t, err)
	assert.Equal(t, types.DeploymentStatusSucceeded, got.DeploymentInfo.Status)
	assert.Equal(t, types.DeploymentCreatorUser, got.DeploymentInfo.Creator)

	tags, err := cd.ListTagsForResource(ctx, &awscd.ListTagsForResourceInput{
		ResourceArn: aws.String("arn:aws:codedeploy:us-east-1:123456789012:application:shop:deploymentgroup:prod"),
	})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)
	assert.Equal(t, codedeploy.TagLifecycleMode, *tags.Tags[0].Key)

	apps, err := cd.ListApplications(ctx, &awscd.ListApplicationsInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"shop"}, apps.Applications)

	_, err = cd.ContinueDeployment(ctx, &awscd.ContinueDeploymentInput{DeploymentId: id})
	var notReady *types.DeploymentIsNotInReadyStateException
	assert.ErrorAs(t, err, &notReady)
}
