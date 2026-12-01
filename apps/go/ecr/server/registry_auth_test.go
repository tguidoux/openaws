package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

const (
	testAccount = "123456789012"
	testRegion  = "us-east-1"
	iamToken    = "shared-openaws-token"
)

// fakeIAM is an in-memory OpenIAM resolver: access key -> secret + identity.
type fakeIAM struct {
	users map[string]fakeUser
}

type fakeUser struct {
	secret string
	id     *iampolicy.Identity
}

type invalidKey struct{}

func (invalidKey) Error() string   { return "InvalidClientTokenId" }
func (invalidKey) AWSCode() string { return "InvalidClientTokenId" }
func (invalidKey) AWSMessage() string {
	return "The security token included in the request is invalid."
}
func (invalidKey) HTTPStatus() int { return http.StatusForbidden }

func (f *fakeIAM) SigningKey(accessKeyID, _, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	u, ok := f.users[accessKeyID]
	if !ok {
		return nil, nil, invalidKey{}
	}
	return credentials.DeriveSigningKey(u.secret, date, region, service), u.id, nil
}

func (f *fakeIAM) AuthenticateSecret(accessKeyID, secret, _ string) (*iampolicy.Identity, error) {
	u, ok := f.users[accessKeyID]
	if !ok || u.secret != secret {
		return nil, invalidKey{}
	}
	return u.id, nil
}

func (f *fakeIAM) add(name, accessKeyID string, actions ...string) string {
	arn := "arn:aws:iam::" + testAccount + ":user/" + name
	quoted := make([]string, len(actions))
	for i, a := range actions {
		quoted[i] = `"` + a + `"`
	}
	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[` + strings.Join(quoted, ",") + `],"Resource":"*"}]}`
	f.users[accessKeyID] = fakeUser{secret: "secret-" + name, id: &iampolicy.Identity{
		Type: iampolicy.TypeUser, ARN: arn, Account: testAccount, UserID: "AIDA" + name,
		UserName: name, AccessKeyID: accessKeyID, Policies: []string{policy},
	}}
	return arn
}

type registryFixture struct {
	t      *testing.T
	url    string
	engine *ecr.Engine
	iam    *fakeIAM
	creds  *credentials.MemoryCredentialStore
}

// newRegistryFixture runs the ECR API behind the real auth middleware, with
// OpenIAM (a fake internal API) when withIAM is set.
func newRegistryFixture(t *testing.T, withIAM bool) *registryFixture {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: testRegion, AccountID: testAccount, Secret: []byte("server-secret"),
		NodeAddress: "localhost:9400", Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	f := &registryFixture{t: t, engine: engine, iam: &fakeIAM{users: map[string]fakeUser{}}, creds: credentials.NewMemoryCredentialStore()}

	var enf *iamauth.Enforcement
	if withIAM {
		iamSrv := httptest.NewServer(iamauth.NewHandler(iamToken, f.iam, log))
		t.Cleanup(iamSrv.Close)
		enf = iamauth.Setup(iamauth.Options{
			Token: iamToken, Config: iamauth.Config{URL: iamSrv.URL, CacheSeconds: -1},
			Service: "ecr", Account: testAccount, Map: resourceMapper(engine),
		})
	}
	h := handlers.NewHandler(engine, log, handlers.Options{
		RegistryAuth: newRegistryAuthenticator(engine, f.creds, enf, testRegion, true),
	})
	srv := httptest.NewServer(newAuthMiddleware(f.creds, testRegion, enf, log)(h))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	for _, repo := range []string{"team-a/app", "team-b/app", "shared"} {
		_, err := engine.CreateRepository(context.Background(), ecr.CreateRepositoryInput{RepositoryName: repo})
		require.NoError(t, err)
	}
	return f
}

// login calls GetAuthorizationToken with an access key and returns the
// Basic Authorization header docker would send.
func (f *registryFixture) login(accessKeyID, secret string) string {
	f.t.Helper()
	client := awsecr.NewFromConfig(aws.Config{
		Region: testRegion, BaseEndpoint: aws.String(f.url),
		Credentials: awscreds.NewStaticCredentialsProvider(accessKeyID, secret, ""),
	})
	out, err := client.GetAuthorizationToken(context.Background(), &awsecr.GetAuthorizationTokenInput{})
	require.NoError(f.t, err)
	require.Len(f.t, out.AuthorizationData, 1)
	return "Basic " + aws.ToString(out.AuthorizationData[0].AuthorizationToken)
}

func (f *registryFixture) do(method, path, auth string, body []byte, headers ...string) *http.Response {
	f.t.Helper()
	req, err := http.NewRequest(method, f.url+path, bytes.NewReader(body))
	require.NoError(f.t, err)
	req.Header.Set("Authorization", auth)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

var testLayer = []byte("layer content")

func testManifest() []byte {
	return []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:%s","size":7},"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"%s","size":%d}]}`,
		strings.Repeat("b", 64), blob.Digest(testLayer), len(testLayer)))
}

// push uploads the layer and the manifest of repo:tag and returns the
// status codes of both requests.
func (f *registryFixture) push(auth, repo, tag string) (int, int) {
	f.t.Helper()
	blobResp := f.do(http.MethodPost, "/v2/"+repo+"/blobs/uploads/?digest="+blob.Digest(testLayer), auth, testLayer)
	manifestResp := f.do(http.MethodPut, "/v2/"+repo+"/manifests/"+tag, auth, testManifest(),
		"Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
	return blobResp.StatusCode, manifestResp.StatusCode
}

func tokenAccessKey(t *testing.T, engine *ecr.Engine, auth string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
	require.NoError(t, err)
	user, token, _ := strings.Cut(string(raw), ":")
	require.Equal(t, "AWS", user)
	claims, err := engine.ParseAuthorizationToken(token)
	require.NoError(t, err)
	return claims.AccessKeyID
}

func TestRegistryTokenIsBoundToCaller(t *testing.T) {
	f := newRegistryFixture(t, false)
	cred, err := f.creds.Import("ci", "AKIAREGISTRYCI", "ci-secret", testRegion, testAccount)
	require.NoError(t, err)

	auth := f.login("AKIAREGISTRYCI", "ci-secret")
	assert.Equal(t, "AKIAREGISTRYCI", tokenAccessKey(t, f.engine, auth), "the token is issued for the caller, not anonymous")

	blobCode, manifestCode := f.push(auth, "team-a/app", "v1")
	assert.Equal(t, http.StatusCreated, blobCode)
	assert.Equal(t, http.StatusCreated, manifestCode, "without OpenIAM a valid credential may push")

	// Deleting the access key revokes its outstanding registry tokens.
	require.NoError(t, f.creds.Delete(cred.ID))
	resp := f.do(http.MethodGet, "/v2/team-a/app/manifests/v1", auth, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp = f.do(http.MethodGet, "/v2/", auth, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestRegistryDeniesTokenOnlyPrincipal(t *testing.T) {
	f := newRegistryFixture(t, true)
	f.iam.add("admin", "AKIAADMIN", "ecr:*")
	f.iam.add("mallory", "AKIAMALLORY", "ecr:GetAuthorizationToken")

	admin := f.login("AKIAADMIN", "secret-admin")
	blobCode, manifestCode := f.push(admin, "team-b/app", "latest")
	require.Equal(t, http.StatusCreated, blobCode)
	require.Equal(t, http.StatusCreated, manifestCode, "an allowed principal can push")

	mallory := f.login("AKIAMALLORY", "secret-mallory")
	assert.Equal(t, "AKIAMALLORY", tokenAccessKey(t, f.engine, mallory))

	// The version check only needs a valid token.
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/v2/", mallory, nil).StatusCode)

	blobCode, manifestCode = f.push(mallory, "team-b/app", "latest")
	assert.Equal(t, http.StatusForbidden, blobCode, "layer upload needs ecr:InitiateLayerUpload")
	assert.Equal(t, http.StatusForbidden, manifestCode, "overwriting a tag needs ecr:PutImage")

	digest := blob.Digest(testLayer)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v2/team-b/app/manifests/latest"},
		{http.MethodHead, "/v2/team-b/app/manifests/latest"},
		{http.MethodDelete, "/v2/team-b/app/manifests/latest"},
		{http.MethodGet, "/v2/team-b/app/blobs/" + digest},
		{http.MethodDelete, "/v2/team-b/app/blobs/" + digest},
		{http.MethodGet, "/v2/team-b/app/tags/list"},
		{http.MethodPost, "/v2/team-a/app/blobs/uploads/?mount=" + digest + "&from=team-b/app"},
	} {
		resp := f.do(tc.method, tc.path, mallory, nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s %s", tc.method, tc.path)
	}
	denied := f.do(http.MethodPut, "/v2/team-b/app/manifests/latest", mallory, testManifest())
	assert.Contains(t, readBody(t, denied), `"DENIED"`)

	// The catalog lists only the repositories the caller may describe.
	resp := f.do(http.MethodGet, "/v2/_catalog", mallory, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.JSONEq(t, `{"repositories":[]}`, readBody(t, resp))

	// The image is untouched; the admin can still pull and delete it.
	resp = f.do(http.MethodGet, "/v2/team-b/app/manifests/latest", admin, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.JSONEq(t, string(testManifest()), readBody(t, resp))
	assert.Equal(t, http.StatusAccepted, f.do(http.MethodDelete, "/v2/team-b/app/manifests/latest", admin, nil).StatusCode)

	// A token whose key no longer exists in OpenIAM is rejected.
	delete(f.iam.users, "AKIAADMIN")
	assert.Equal(t, http.StatusUnauthorized, f.do(http.MethodGet, "/v2/team-b/app/tags/list", admin, nil).StatusCode)
}

func TestRegistryScopedPrincipal(t *testing.T) {
	f := newRegistryFixture(t, true)
	f.iam.add("admin", "AKIAADMIN", "ecr:*")
	f.iam.add("puller", "AKIAPULLER", "ecr:GetAuthorizationToken", "ecr:BatchGetImage",
		"ecr:GetDownloadUrlForLayer", "ecr:BatchCheckLayerAvailability", "ecr:ListImages")
	admin := f.login("AKIAADMIN", "secret-admin")
	_, code := f.push(admin, "team-a/app", "v1")
	require.Equal(t, http.StatusCreated, code)

	puller := f.login("AKIAPULLER", "secret-puller")
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/v2/team-a/app/manifests/v1", puller, nil).StatusCode)
	assert.Equal(t, http.StatusOK, f.do(http.MethodHead, "/v2/team-a/app/blobs/"+blob.Digest(testLayer), puller, nil).StatusCode)
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/v2/team-a/app/tags/list", puller, nil).StatusCode)
	_, code = f.push(puller, "team-a/app", "v2")
	assert.Equal(t, http.StatusForbidden, code, "a pull-only principal cannot push")
	assert.Equal(t, http.StatusForbidden, f.do(http.MethodDelete, "/v2/team-a/app/manifests/v1", puller, nil).StatusCode)
}

func TestRegistryRespectsRepositoryPolicy(t *testing.T) {
	f := newRegistryFixture(t, true)
	arn := f.iam.add("ci", "AKIACI", "ecr:GetAuthorizationToken")
	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"` + arn + `"},` +
		`"Action":["ecr:InitiateLayerUpload","ecr:UploadLayerPart","ecr:CompleteLayerUpload","ecr:PutImage","ecr:BatchGetImage"]}]}`
	require.NoError(t, f.engine.SetRepositoryPolicy(context.Background(), "shared", policy, false))

	ci := f.login("AKIACI", "secret-ci")
	blobCode, manifestCode := f.push(ci, "shared", "v1")
	assert.Equal(t, http.StatusCreated, blobCode, "the repository policy grants the layer upload")
	assert.Equal(t, http.StatusCreated, manifestCode, "the repository policy grants PutImage")
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/v2/shared/manifests/v1", ci, nil).StatusCode)

	_, manifestCode = f.push(ci, "team-a/app", "v1")
	assert.Equal(t, http.StatusForbidden, manifestCode, "the policy of another repository grants nothing")
	assert.Equal(t, http.StatusForbidden, f.do(http.MethodDelete, "/v2/shared/manifests/v1", ci, nil).StatusCode,
		"BatchDeleteImage is not granted by the policy")
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	var buf bytes.Buffer
	_, err := buf.ReadFrom(resp.Body)
	require.NoError(t, err)
	return buf.String()
}
