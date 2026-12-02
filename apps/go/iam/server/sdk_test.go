package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/iam/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/iam/oidctest"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const (
	sdkIssuer   = "https://kubernetes.default.svc.cluster.local"
	sdkProvider = "arn:aws:iam::123456789012:oidc-provider/kubernetes.default.svc.cluster.local"
	sdkRoleARN  = "arn:aws:iam::123456789012:role/ci-deployer"
)

// TestAWSSDKAssumeRoleWithWebIdentity registers a Kubernetes issuer and a
// role with the AWS SDK IAM client, then exchanges a ServiceAccount token
// with the SDK STS client (which sends AssumeRoleWithWebIdentity unsigned)
// and through the default credential chain (AWS_WEB_IDENTITY_TOKEN_FILE).
func TestAWSSDKAssumeRoleWithWebIdentity(t *testing.T) {
	ctx := context.Background()
	log := logger.New("sdk-test", logger.UncontextualLoggerType)
	root := credentials.NewMemoryCredentialStore()
	_, err := root.Import("root", "AKIAROOTSDKTEST00001", "root-sdk-test-secret", "us-east-1", "123456789012")
	require.NoError(t, err)
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012", RootCredentials: root})
	srv := httptest.NewServer(middleware.RequestLogger(log)(newAuthMiddleware(engine, log)(handlers.NewHandler(engine, log))))
	defer srv.Close()

	rootCfg := aws.Config{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL),
		Credentials: awscreds.NewStaticCredentialsProvider("AKIAROOTSDKTEST00001", "root-sdk-test-secret", "")}
	iamClient := awsiam.NewFromConfig(rootCfg)
	_, err = iamClient.CreateOpenIDConnectProvider(ctx, &awsiam.CreateOpenIDConnectProviderInput{
		Url: aws.String(sdkIssuer), ClientIDList: []string{"sts.amazonaws.com"},
		ThumbprintList: []string{"0000000000000000000000000000000000000000"},
	})
	require.NoError(t, err)
	got, err := iamClient.GetOpenIDConnectProvider(ctx, &awsiam.GetOpenIDConnectProviderInput{OpenIDConnectProviderArn: aws.String(sdkProvider)})
	require.NoError(t, err)
	assert.Equal(t, "kubernetes.default.svc.cluster.local", aws.ToString(got.Url))
	assert.Equal(t, []string{"sts.amazonaws.com"}, got.ClientIDList)

	key := oidctest.NewRSAKey("sa-key")
	require.NoError(t, engine.PutOpenIDConnectProviderJWKS(sdkProvider, oidctest.JWKS(key)))
	_, err = iamClient.CreateRole(ctx, &awsiam.CreateRoleInput{RoleName: aws.String("ci-deployer"), AssumeRolePolicyDocument: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"` + sdkProvider + `"},
		"Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringEquals":{
		"kubernetes.default.svc.cluster.local:sub":"system:serviceaccount:arc-runners:ci-deployer",
		"kubernetes.default.svc.cluster.local:aud":"sts.amazonaws.com"}}}]}`)})
	require.NoError(t, err)
	token := key.Sign(oidctest.Claims(sdkIssuer, "arc-runners", "ci-deployer", "sts.amazonaws.com", time.Now()))

	// The STS client resolves AssumeRoleWithWebIdentity with anonymous auth.
	stsClient := sts.NewFromConfig(aws.Config{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL)})
	out, err := stsClient.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String(sdkRoleARN), RoleSessionName: aws.String("run-42"), WebIdentityToken: aws.String(token),
	})
	require.NoError(t, err)
	assert.Equal(t, "system:serviceaccount:arc-runners:ci-deployer", aws.ToString(out.SubjectFromWebIdentityToken))
	assert.Equal(t, "kubernetes.default.svc.cluster.local", aws.ToString(out.Provider))
	assert.Equal(t, "sts.amazonaws.com", aws.ToString(out.Audience))
	require.NotNil(t, out.Credentials)

	session := sts.NewFromConfig(aws.Config{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL),
		Credentials: awscreds.NewStaticCredentialsProvider(aws.ToString(out.Credentials.AccessKeyId),
			aws.ToString(out.Credentials.SecretAccessKey), aws.ToString(out.Credentials.SessionToken))})
	who, err := session.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:sts::123456789012:assumed-role/ci-deployer/run-42", aws.ToString(who.Arn))

	// Other unsigned calls are still refused.
	_, err = stsClient.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.Error(t, err)

	// A token for another ServiceAccount is denied by the trust policy.
	_, err = stsClient.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String(sdkRoleARN), RoleSessionName: aws.String("run-43"),
		WebIdentityToken: aws.String(key.Sign(oidctest.Claims(sdkIssuer, "default", "default", "sts.amazonaws.com", time.Now()))),
	})
	require.ErrorContains(t, err, "AccessDenied")

	// The default credential chain, as configured in a pod.
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte(token), 0o600))
	for k, v := range map[string]string{
		"AWS_ACCESS_KEY_ID": "", "AWS_SECRET_ACCESS_KEY": "", "AWS_SESSION_TOKEN": "", "AWS_PROFILE": "",
		"AWS_CONFIG_FILE": filepath.Join(dir, "none"), "AWS_SHARED_CREDENTIALS_FILE": filepath.Join(dir, "none"),
		"AWS_REGION": "us-east-1", "AWS_ROLE_ARN": sdkRoleARN, "AWS_WEB_IDENTITY_TOKEN_FILE": tokenFile,
		"AWS_ROLE_SESSION_NAME": "pod-session", "AWS_ENDPOINT_URL_STS": srv.URL, "AWS_EC2_METADATA_DISABLED": "true",
	} {
		t.Setenv(k, v)
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	require.NoError(t, err)
	podCreds, err := cfg.Credentials.Retrieve(ctx)
	require.NoError(t, err)
	assert.Regexp(t, `^ASIA`, podCreds.AccessKeyID)
	who, err = sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:sts::123456789012:assumed-role/ci-deployer/pod-session", aws.ToString(who.Arn))
}
