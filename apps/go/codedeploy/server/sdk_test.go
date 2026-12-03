package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awscd "github.com/aws/aws-sdk-go-v2/service/codedeploy"
	"github.com/aws/aws-sdk-go-v2/service/codedeploy/types"
	"github.com/aws/smithy-go"
	"github.com/fxamacker/cbor/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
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
	// Same chain as main.go: protocol detection, request logging, auth.
	srv := httptest.NewServer(handlers.WithProtocol(middleware.RequestLogger(log)(newAuthMiddleware(creds, "us-east-1", nil, log)(api))))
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
		OnPremisesInstanceTagFilters: []types.TagFilter{
			{Key: aws.String("env"), Value: aws.String("prod"), Type: types.TagFilterTypeKeyAndValue},
		},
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

	// The AWS form of a deployment group ARN (what Terraform builds) names the same group.
	tags, err = cd.ListTagsForResource(ctx, &awscd.ListTagsForResourceInput{
		ResourceArn: aws.String("arn:aws:codedeploy:us-east-1:123456789012:deploymentgroup:shop/prod"),
	})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)

	prodGroup, err := cd.GetDeploymentGroup(ctx, &awscd.GetDeploymentGroupInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"),
	})
	require.NoError(t, err)
	assert.Equal(t, types.OutdatedInstancesStrategyUpdate, prodGroup.DeploymentGroupInfo.OutdatedInstancesStrategy)
	require.Len(t, prodGroup.DeploymentGroupInfo.OnPremisesInstanceTagFilters, 1)
	assert.Equal(t, "env", *prodGroup.DeploymentGroupInfo.OnPremisesInstanceTagFilters[0].Key)

	// The ARN without an account (Terraform with skip_requesting_account_id) names the same app.
	_, err = cd.ListTagsForResource(ctx, &awscd.ListTagsForResourceInput{
		ResourceArn: aws.String("arn:aws:codedeploy:us-east-1::application:shop"),
	})
	require.NoError(t, err)

	cfg, err := cd.GetDeploymentConfig(ctx, &awscd.GetDeploymentConfigInput{
		DeploymentConfigName: aws.String("CodeDeployDefault.HalfAtATime"),
	})
	require.NoError(t, err)
	require.NotNil(t, cfg.DeploymentConfigInfo.MinimumHealthyHosts)
	assert.Equal(t, types.MinimumHealthyHostsTypeFleetPercent, cfg.DeploymentConfigInfo.MinimumHealthyHosts.Type)
	assert.Equal(t, int32(50), cfg.DeploymentConfigInfo.MinimumHealthyHosts.Value)

	apps, err := cd.ListApplications(ctx, &awscd.ListApplicationsInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"shop"}, apps.Applications)

	_, err = cd.ContinueDeployment(ctx, &awscd.ContinueDeploymentInput{DeploymentId: id})
	var notReady *types.DeploymentIsNotInReadyStateException
	assert.ErrorAs(t, err, &notReady)
}

// rawCBOR posts a raw body to the RPCv2 path of action.
func rawCBOR(t *testing.T, url, action string, body []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+handlers.RPCv2PathPrefix+action, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", handlers.CBORContentType)
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func newOpenServer(t *testing.T) string {
	t.Helper()
	log := logger.New("sdk-test", logger.UncontextualLoggerType)
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	handler := handlers.NewHandler(engine, log)
	srv := httptest.NewServer(handlers.WithProtocol(middleware.RequestLogger(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleAPIRequest(w, r, handler)
	}))))
	t.Cleanup(srv.Close)
	return srv.URL
}

func decodeCBORError(t *testing.T, resp *http.Response) map[string]string {
	t.Helper()
	assert.Equal(t, handlers.CBORContentType, resp.Header.Get("Content-Type"))
	assert.Equal(t, "rpc-v2-cbor", resp.Header.Get("Smithy-Protocol"))
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	out := map[string]string{}
	require.NoError(t, cbor.Unmarshal(data, &out))
	return out
}

func TestRPCv2Errors(t *testing.T) {
	url := newOpenServer(t)

	resp := rawCBOR(t, url, "ListApplications", []byte{0xff, 0x00, 0x13})
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, "com.amazonaws.codedeploy#SerializationException", decodeCBORError(t, resp)["__type"])

	resp = rawCBOR(t, url, "NoSuchAction", nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, "com.amazonaws.codedeploy#UnknownOperationException", decodeCBORError(t, resp)["__type"])

	resp = rawCBOR(t, url, "A/B", nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, "com.amazonaws.codedeploy#UnknownOperationException", decodeCBORError(t, resp)["__type"])
}

// TestAWSSDKAuthErrorIsTyped checks auth failures are CBOR-encoded so the SDK
// reports the error code instead of a deserialization failure.
func TestAWSSDKAuthErrorIsTyped(t *testing.T) {
	cd := newSDKClient(t)
	bad := awscd.New(cd.Options(), func(o *awscd.Options) {
		o.Credentials = awscreds.NewStaticCredentialsProvider("AKIACODEDEPLOYTEST", "wrong-secret", "")
	})
	_, err := bad.ListApplications(context.Background(), &awscd.ListApplicationsInput{})
	require.Error(t, err)
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "SignatureDoesNotMatch", apiErr.ErrorCode())
}

func TestAWSSDKTimestamps(t *testing.T) {
	ctx := context.Background()
	cd := newSDKClient(t)
	_, err := cd.CreateApplication(ctx, &awscd.CreateApplicationInput{ApplicationName: aws.String("shop")})
	require.NoError(t, err)
	_, err = cd.CreateDeploymentGroup(ctx, &awscd.CreateDeploymentGroupInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"),
		ServiceRoleArn: aws.String("arn:aws:iam::123456789012:role/deploy"),
	})
	require.NoError(t, err)
	created, err := cd.CreateDeployment(ctx, &awscd.CreateDeploymentInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"),
		Revision: &types.RevisionLocation{RevisionType: types.RevisionLocationTypeString, String_: &types.RawString{Content: aws.String("v1")}},
	})
	require.NoError(t, err)
	got, err := cd.GetDeployment(ctx, &awscd.GetDeploymentInput{DeploymentId: created.DeploymentId})
	require.NoError(t, err)
	require.NotNil(t, got.DeploymentInfo.CreateTime)
	assert.WithinDuration(t, time.Now(), *got.DeploymentInfo.CreateTime, time.Minute)
}
