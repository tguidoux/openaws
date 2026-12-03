package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awscd "github.com/aws/aws-sdk-go-v2/service/codedeploy"
	"github.com/aws/aws-sdk-go-v2/service/codedeploy/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const testSecret = "codedeploy-iam-secret"

// fakeIAM is an OpenIAM resolver with fixed identities per access key, all
// sharing testSecret.
type fakeIAM map[string]*iampolicy.Identity

func (f fakeIAM) SigningKey(accessKeyID, _, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	id, ok := f[accessKeyID]
	if !ok {
		return nil, nil, unknownKey{}
	}
	return credentials.DeriveSigningKey(testSecret, date, region, service), id, nil
}

func (f fakeIAM) AuthenticateSecret(accessKeyID, _, _ string) (*iampolicy.Identity, error) {
	_, id, err := f.SigningKey(accessKeyID, "", "", "", "")
	return id, err
}

type unknownKey struct{}

func (unknownKey) Error() string      { return "unknown access key" }
func (unknownKey) AWSCode() string    { return "InvalidClientTokenId" }
func (unknownKey) AWSMessage() string { return "unknown access key" }
func (unknownKey) HTTPStatus() int    { return http.StatusForbidden }

func user(name, policy string) *iampolicy.Identity {
	return &iampolicy.Identity{
		Type: iampolicy.TypeUser, ARN: "arn:aws:iam::123456789012:user/" + name, Account: "123456789012",
		UserName: name, AccessKeyID: "AKIA" + name, Policies: []string{policy},
	}
}

// newIAMServer serves the API behind SigV4 + OpenIAM enforcement (as main.go
// does) with a gated group shop/prod.
func newIAMServer(t *testing.T, users ...*iampolicy.Identity) (*httptest.Server, *codedeploy.Engine) {
	t.Helper()
	log := logger.New("iam-test", logger.UncontextualLoggerType)
	resolver := fakeIAM{}
	for _, u := range users {
		resolver[u.AccessKeyID] = u
	}
	iamSrv := httptest.NewServer(iamauth.NewHandler("tok", resolver, log))
	t.Cleanup(iamSrv.Close)
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	_, err = engine.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = engine.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop, WaitTimeInMinutes: 60},
		},
	})
	require.NoError(t, err)
	enf := iamauth.Setup(iamauth.Options{Token: "tok", Config: iamauth.Config{URL: iamSrv.URL, CacheSeconds: -1},
		Service: "codedeploy", Account: "123456789012", Map: resourceMapper(engine)})
	handler := handlers.NewHandler(engine, log)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handleAPIRequest(w, r, handler) })
	srv := httptest.NewServer(handlers.WithProtocol(middleware.RequestLogger(log)(
		newAuthMiddleware(credentials.NewMemoryCredentialStore(), "us-east-1", enf, log)(api))))
	t.Cleanup(srv.Close)
	return srv, engine
}

func sdkClient(srv *httptest.Server, u *iampolicy.Identity, autoApprove bool) *awscd.Client {
	opts := []func(*awscd.Options){}
	if autoApprove {
		opts = append(opts, awscd.WithAPIOptions(smithyhttp.AddHeaderValue(handlers.AutoApproveHeader, "true")))
	}
	return awscd.NewFromConfig(aws.Config{
		Region:       "us-east-1",
		Credentials:  awscreds.NewStaticCredentialsProvider(u.AccessKeyID, testSecret, ""),
		BaseEndpoint: aws.String(srv.URL),
	}, opts...)
}

const (
	deployerPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["codedeploy:CreateDeployment","codedeploy:GetDeployment"],"Resource":"*"}]}`
	trustedPolicy  = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["codedeploy:CreateDeployment","codedeploy:GetDeployment","codedeploy:ContinueDeployment"],"Resource":"*"}]}`
)

var revision = &types.RevisionLocation{RevisionType: types.RevisionLocationTypeString,
	String_: &types.RawString{Content: aws.String("sha=abc")}}

func TestAutoApproveAllowedWithApprovalPermission(t *testing.T) {
	ctx := context.Background()
	trusted := user("trusted", trustedPolicy)
	srv, engine := newIAMServer(t, trusted)

	out, err := sdkClient(srv, trusted, true).CreateDeployment(ctx, &awscd.CreateDeploymentInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"), Revision: revision,
	})
	require.NoError(t, err)
	d, err := engine.GetDeployment(aws.ToString(out.DeploymentId))
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, d.Status, "the gated group's approval is skipped")
	assert.Equal(t, codedeploy.ApprovalAutoDeployment, d.ApprovalMode)
	assert.Equal(t, trusted.ARN, d.ApprovedBy)
	assert.Equal(t, trusted.ARN, d.CreatedBy)

	// Without the request, the same caller's deployment waits for approval.
	out, err = sdkClient(srv, trusted, false).CreateDeployment(ctx, &awscd.CreateDeploymentInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"), Revision: revision,
	})
	require.NoError(t, err)
	got, err := sdkClient(srv, trusted, false).GetDeployment(ctx, &awscd.GetDeploymentInput{DeploymentId: out.DeploymentId})
	require.NoError(t, err)
	assert.Equal(t, types.DeploymentStatusReady, got.DeploymentInfo.Status)

	// ContinueDeployment records the approver; GetDeployment returns the trail.
	_, err = sdkClient(srv, trusted, false).ContinueDeployment(ctx, &awscd.ContinueDeploymentInput{DeploymentId: out.DeploymentId})
	require.NoError(t, err)
	info := getDeploymentJSON(t, srv, trusted, aws.ToString(out.DeploymentId))
	assert.Equal(t, "manual", info["approvalMode"])
	assert.Equal(t, trusted.ARN, info["approvedBy"])
	assert.Equal(t, trusted.ARN, info["createdBy"])
}

func TestAutoApproveDeniedWithoutApprovalPermission(t *testing.T) {
	ctx := context.Background()
	deployer := user("deployer", deployerPolicy)
	srv, engine := newIAMServer(t, deployer)

	_, err := sdkClient(srv, deployer, true).CreateDeployment(ctx, &awscd.CreateDeploymentInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"), Revision: revision,
	})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "AccessDenied", apiErr.ErrorCode())
	assert.Contains(t, apiErr.ErrorMessage(), "codedeploy:ContinueDeployment")

	// The member form (JSON 1.1) is denied too: no silent fallback to Ready.
	rec := signedJSON(t, srv, deployer, "CreateDeployment",
		`{"applicationName":"shop","deploymentGroupName":"prod","autoApprove":true,"revision":{"revisionType":"String","string":{"content":"x"}}}`)
	assert.Equal(t, http.StatusBadRequest, rec.StatusCode)
	var body map[string]any
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&body))
	assert.Equal(t, "AccessDenied", body["__type"])

	all, err := engine.ListDeployments("shop", "prod", nil)
	require.NoError(t, err)
	assert.Empty(t, all, "denied requests create nothing")

	// Without auto-approve the deployer still creates gated deployments.
	out, err := sdkClient(srv, deployer, false).CreateDeployment(ctx, &awscd.CreateDeploymentInput{
		ApplicationName: aws.String("shop"), DeploymentGroupName: aws.String("prod"), Revision: revision,
	})
	require.NoError(t, err)
	d, err := engine.GetDeployment(aws.ToString(out.DeploymentId))
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentReady, d.Status)
}

func getDeploymentJSON(t *testing.T, srv *httptest.Server, u *iampolicy.Identity, id string) map[string]any {
	t.Helper()
	resp := signedJSON(t, srv, u, "GetDeployment", `{"deploymentId":"`+id+`"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		DeploymentInfo map[string]any `json:"deploymentInfo"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out.DeploymentInfo
}

// signedJSON sends a SigV4-signed AWS JSON 1.1 request.
func signedJSON(t *testing.T, srv *httptest.Server, u *iampolicy.Identity, action, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/", bytes.NewReader([]byte(body)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", handlers.JSONContentType)
	req.Header.Set(handlers.TargetHeader, handlers.AWSTargetPrefix+action)
	hash := sha256Hex(body)
	req.Header.Set("X-Amz-Content-Sha256", hash)
	err = v4.NewSigner().SignHTTP(context.Background(), aws.Credentials{AccessKeyID: u.AccessKeyID, SecretAccessKey: testSecret},
		req, hash, "codedeploy", "us-east-1", time.Now())
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
