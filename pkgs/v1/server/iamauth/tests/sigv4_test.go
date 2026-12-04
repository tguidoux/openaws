package tests

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth/iamauthtest"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

const region = "us-east-1"

func verifier(o *iamauthtest.OpenIAM) *iamauth.SigV4Verifier {
	return &iamauth.SigV4Verifier{Services: []string{"monitoring", "aps"}, Region: region, IAM: o.Enforcement("cloudwatch", nil)}
}

func signed(t *testing.T, c iamauthtest.Credentials, service string, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://cloudwatch:9340/api/v1/write", strings.NewReader(body))
	iamauthtest.Sign(t, r, []byte(body), c, service, region)
	return r
}

func authCode(t *testing.T, err error) string {
	t.Helper()
	var ae *middleware.AuthError
	require.True(t, errors.As(err, &ae), "want an *AuthError, got %v", err)
	return ae.Code
}

func TestSigV4VerifierAcceptsWebIdentitySession(t *testing.T) {
	o := iamauthtest.New(t)
	v := verifier(o)
	creds := o.Session(t, "alloy", "cloudwatch:PutMetricData")

	for _, service := range []string{"monitoring", "aps"} {
		served, caller, err := v.Verify(signed(t, creds, service, "payload"), "PutMetricData", nil, nil)
		require.NoError(t, err, service)
		assert.Equal(t, iamauthtest.Account, caller.Account("fallback"), "metrics go to the role's account")
		assert.Contains(t, caller.Identity.ARN, ":assumed-role/alloy/")
		body, _ := io.ReadAll(served.Body)
		assert.Equal(t, "payload", string(body), "the body is restored for the handler")
	}
}

func TestSigV4VerifierRejectsBadSessions(t *testing.T) {
	o := iamauthtest.New(t)
	v := verifier(o)
	creds := o.Session(t, "alloy", "cloudwatch:PutMetricData")
	reader := o.Session(t, "reader", "cloudwatch:GetMetricData")

	// Wrong signing service.
	_, _, err := v.Verify(signed(t, creds, "sqs", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "InvalidSignatureException", authCode(t, err))

	// Missing session token.
	noToken := creds
	noToken.SessionToken = ""
	_, _, err = v.Verify(signed(t, noToken, "monitoring", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "InvalidClientTokenId", authCode(t, err))

	// Wrong session token.
	wrong := creds
	wrong.SessionToken = "not-the-token"
	_, _, err = v.Verify(signed(t, wrong, "monitoring", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "InvalidClientTokenId", authCode(t, err))

	// Tampered body.
	r := signed(t, creds, "monitoring", "x")
	r.Body = io.NopCloser(bytes.NewReader([]byte("y")))
	_, _, err = v.Verify(r, "PutMetricData", nil, nil)
	assert.Error(t, err)

	// The role lacks the action.
	_, _, err = v.Verify(signed(t, reader, "monitoring", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "AccessDenied", authCode(t, err))
	_, _, err = v.Verify(signed(t, reader, "monitoring", "x"), "GetMetricData", nil, nil)
	assert.NoError(t, err)

	// Expired session.
	o.Advance(2 * time.Hour)
	_, _, err = v.Verify(signed(t, creds, "monitoring", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "ExpiredToken", authCode(t, err))
}

func TestSigV4VerifierSessionPolicy(t *testing.T) {
	o := iamauthtest.New(t)
	arn := o.WebIdentityRole(t, "scoped", "ns", "sa", "cloudwatch:*")
	creds := o.AssumeRoleWithWebIdentity(t, arn, "ns", "sa", iamauthtest.Policy("cloudwatch:GetMetricData"))
	v := verifier(o)
	_, _, err := v.Verify(signed(t, creds, "monitoring", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "AccessDenied", authCode(t, err), "the session policy restricts the role")
	_, _, err = v.Verify(signed(t, creds, "monitoring", "x"), "GetMetricData", nil, nil)
	assert.NoError(t, err)
}

func TestSigV4VerifierLocalCredentials(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	cred, err := store.Create("alloy", region, "222222222222")
	require.NoError(t, err)
	v := &iamauth.SigV4Verifier{Services: []string{"monitoring", "aps"}, Region: region, Credentials: store}
	c := iamauthtest.Credentials{AccessKeyID: cred.AccessKeyID, SecretAccessKey: cred.SecretAccessKey}
	_, caller, err := v.Verify(signed(t, c, "aps", "x"), "PutMetricData", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "222222222222", caller.Account("fallback"))

	c.SecretAccessKey = "wrong"
	_, _, err = v.Verify(signed(t, c, "aps", "x"), "PutMetricData", nil, nil)
	assert.Equal(t, "SignatureDoesNotMatch", authCode(t, err))
}

func TestCheckKeyWithSessionToken(t *testing.T) {
	o := iamauthtest.New(t)
	enf := o.Enforcement("cloudwatch", nil)
	creds := o.Session(t, "pusher", "cloudwatch:PutMetricData")
	ctx := context.Background()

	id, err := enf.CheckKey(ctx, nil, creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken, "PutMetricData", "*", nil)
	require.NoError(t, err)
	assert.Equal(t, iamauthtest.Account, id.Account)

	_, err = enf.CheckKey(ctx, nil, creds.AccessKeyID, creds.SecretAccessKey, "", "PutMetricData", "*", nil)
	assert.Equal(t, "InvalidClientTokenId", authCode(t, err), "missing session token")
	_, err = enf.CheckKey(ctx, nil, creds.AccessKeyID, creds.SecretAccessKey, "wrong", "PutMetricData", "*", nil)
	assert.Equal(t, "InvalidClientTokenId", authCode(t, err), "wrong session token")
	_, err = enf.CheckKey(ctx, nil, creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken, "GetMetricData", "*", nil)
	assert.Equal(t, "AccessDenied", authCode(t, err), "the role lacks the action")
	o.Advance(2 * time.Hour)
	_, err = enf.CheckKey(ctx, nil, creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken, "PutMetricData", "*", nil)
	assert.Equal(t, "ExpiredToken", authCode(t, err))
}

func TestUISignInWithTemporaryCredentials(t *testing.T) {
	o := iamauthtest.New(t)
	enf := o.Enforcement("sqs", nil)
	admin := o.Session(t, "sqs-admin", "sqs:*")
	reader := o.Session(t, "sqs-reader", "sqs:ListQueues")
	auth := iamauth.UIAuth(iamauth.UIOptions{Service: "sqs", AuthEnabled: true, IAM: enf}).Authenticate

	login := func(c iamauthtest.Credentials) (ui.Principal, error) {
		form := url.Values{"accessKeyId": {c.AccessKeyID}, "secretAccessKey": {c.SecretAccessKey}, ui.SessionTokenField: {c.SessionToken}}
		r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return auth(context.Background(), r, c.AccessKeyID, c.SecretAccessKey)
	}

	p, err := login(admin)
	require.NoError(t, err)
	assert.Contains(t, p.Name, ":assumed-role/sqs-admin/")
	assert.Equal(t, admin.SessionToken, p.SessionToken)
	require.NotNil(t, p.Identity.Expiration)

	// AuthorizeUI resolves the session again with its token.
	r := httptest.NewRequest(http.MethodPost, "/queues", nil)
	r = r.WithContext(ui.WithPrincipal(r.Context(), p))
	assert.NoError(t, enf.AuthorizeUI(r, region, "sqs", "PurgeQueue", nil))

	noToken := admin
	noToken.SessionToken = ""
	_, err = login(noToken)
	assert.ErrorIs(t, err, ui.ErrInvalidLogin, "missing session token")
	wrong := admin
	wrong.SessionToken = "wrong"
	_, err = login(wrong)
	assert.ErrorIs(t, err, ui.ErrInvalidLogin, "wrong session token")
	_, err = login(reader)
	assert.ErrorContains(t, err, "sqs:*", "the role lacks full access")

	o.Advance(2 * time.Hour)
	_, err = login(admin)
	assert.ErrorIs(t, err, ui.ErrInvalidLogin, "expired session")
	assert.Error(t, enf.AuthorizeUI(r, region, "sqs", "PurgeQueue", nil), "the UI session ends with the credentials")
}
