package middleware_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// fakeResolver resolves testCredential to an IAM user identity.
type fakeResolver struct {
	err error
}

var aliceIdentity = &iampolicy.Identity{Type: iampolicy.TypeUser, ARN: "arn:aws:iam::123456789012:user/alice",
	Account: "123456789012", UserName: "alice", AccessKeyID: testCredential.AccessKeyID}

func (f fakeResolver) SigningKey(_ context.Context, accessKeyID, _, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	if accessKeyID != testCredential.AccessKeyID {
		return nil, nil, &middleware.AuthError{Code: "InvalidClientTokenId", Message: "unknown key"}
	}
	return credentials.DeriveSigningKey(testCredential.SecretAccessKey, date, region, service), aliceIdentity, nil
}

func (f fakeResolver) AuthenticateSecret(_ context.Context, accessKeyID, secret, _ string) (*iampolicy.Identity, error) {
	if f.err != nil {
		return nil, f.err
	}
	if accessKeyID != testCredential.AccessKeyID || secret != testCredential.SecretAccessKey {
		return nil, &middleware.AuthError{Code: "SignatureDoesNotMatch", Message: "bad secret"}
	}
	return aliceIdentity, nil
}

func iamAuthOpts(resolver middleware.KeyResolver) middleware.AuthOptions {
	opts := ssmAuthOpts(nil)
	opts.CredStore = nil
	opts.IAM = resolver
	return opts
}

func TestAuthIAMSigV4StoresIdentity(t *testing.T) {
	var got *iampolicy.Identity
	var gotLabel string
	opts := iamAuthOpts(fakeResolver{})
	opts.WithCredential = func(ctx context.Context, cred *credentials.Credential) context.Context {
		gotLabel = cred.Label
		return ctx
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = iampolicy.IdentityFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	rr := httptest.NewRecorder()
	middleware.Auth(opts)(handler).ServeHTTP(rr, buildSignedRequest(testService, "POST", "/", url.Values{}, []byte("{}"), testCredential.SecretAccessKey))

	assert.Equal(t, http.StatusOK, rr.Code)
	if assert.NotNil(t, got) {
		assert.Equal(t, "alice", got.UserName)
	}
	assert.Equal(t, "alice", gotLabel, "WithCredential receives the IAM principal name")
}

func TestAuthIAMRejectsWrongSignatureAndUnknownKeys(t *testing.T) {
	wrapped := middleware.Auth(iamAuthOpts(fakeResolver{}))(testHandler())
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, buildSignedRequest(testService, "POST", "/", url.Values{}, []byte("{}"), "wrong-secret"))
	assert.Contains(t, rr.Body.String(), "SignatureDoesNotMatch")

	rr = httptest.NewRecorder()
	wrapped = middleware.Auth(iamAuthOpts(fakeResolver{err: &middleware.AuthError{Code: "ExpiredToken", Message: "expired"}}))(testHandler())
	wrapped.ServeHTTP(rr, buildSignedRequest(testService, "POST", "/", url.Values{}, []byte("{}"), testCredential.SecretAccessKey))
	assert.Contains(t, rr.Body.String(), "ExpiredToken")
}

func TestAuthIAMFailsClosedWhenUnavailable(t *testing.T) {
	wrapped := middleware.Auth(iamAuthOpts(fakeResolver{err: errors.New("connection refused")}))(testHandler())
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, buildSignedRequest(testService, "POST", "/", url.Values{}, []byte("{}"), testCredential.SecretAccessKey))
	assert.Contains(t, rr.Body.String(), "ServiceUnavailable")
	assert.NotContains(t, rr.Body.String(), "ok")
}

func TestAuthAuthorizeDeniesAndSeesBody(t *testing.T) {
	opts := iamAuthOpts(fakeResolver{})
	var seenBody string
	opts.Authorize = func(r *http.Request, body []byte, id *iampolicy.Identity) error {
		seenBody = string(body)
		if strings.Contains(string(body), "forbidden") {
			return &middleware.AuthError{Code: "AccessDenied", Message: "User: alice is not authorized"}
		}
		return nil
	}
	var handlerBody string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		handlerBody = string(b)
		w.WriteHeader(http.StatusOK)
	})
	wrapped := middleware.Auth(opts)(handler)

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, buildSignedRequest(testService, "POST", "/", url.Values{}, []byte(`{"Name":"ok"}`), testCredential.SecretAccessKey))
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, `{"Name":"ok"}`, seenBody)
	assert.Equal(t, `{"Name":"ok"}`, handlerBody, "the body is restored for the handler")

	rr = httptest.NewRecorder()
	wrapped.ServeHTTP(rr, buildSignedRequest(testService, "POST", "/", url.Values{}, []byte(`{"Name":"forbidden"}`), testCredential.SecretAccessKey))
	assert.Contains(t, rr.Body.String(), "AccessDenied")
}

func TestAuthIAMLegacyQuery(t *testing.T) {
	opts := sqsAuthOpts(nil)
	opts.CredStore = nil
	opts.IAM = fakeResolver{}
	wrapped := middleware.Auth(opts)(testHandler())

	body := url.Values{"Action": {"ListQueues"}, "AWSAccessKeyId": {testCredential.AccessKeyID}, "AWSSecretAccessKey": {testCredential.SecretAccessKey}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	body = url.Values{"Action": {"ListQueues"}, "AWSAccessKeyId": {testCredential.AccessKeyID}, "AWSSecretAccessKey": {"nope"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)
	assert.Contains(t, rr.Body.String(), "SignatureDoesNotMatch")
}
