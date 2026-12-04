// Package iamauthtest runs a real OpenIAM (engine + internal API) for the
// tests of services that enforce OpenIAM, with an OpenID Connect provider so
// tests can exchange a Kubernetes ServiceAccount token for temporary
// credentials (AssumeRoleWithWebIdentity, as IRSA / pod identity does) and
// sign requests with them.
package iamauthtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/iam/oidctest"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

const (
	// Account is the account of the OpenIAM fixture.
	Account = "123456789012"
	// Token is the shared openaws token of the internal API.
	Token = "shared-openaws-token"

	issuerHost = "oidc.k8s.example.com"
	audience   = "sts.amazonaws.com"
)

// Credentials are temporary credentials (or a long-term key without
// SessionToken).
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// AWS returns the credentials for the AWS SDK signer.
func (c Credentials) AWS() aws.Credentials {
	return aws.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken}
}

// OpenIAM is a running OpenIAM fixture.
type OpenIAM struct {
	Engine *iam.Engine
	// URL is the base URL of the internal API.
	URL string

	key   *oidctest.Key
	mu    sync.Mutex
	clock time.Time
}

// New starts OpenIAM with an OIDC provider trusted by web identity roles.
func New(t *testing.T) *OpenIAM {
	t.Helper()
	o := &OpenIAM{key: oidctest.NewRSAKey("k1"), clock: time.Now().UTC()}
	o.Engine = iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: Account, Now: o.now})
	provider, err := o.Engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: "https://" + issuerHost, ClientIDList: []string{audience}})
	if err != nil {
		t.Fatalf("CreateOpenIDConnectProvider: %v", err)
	}
	if err := o.Engine.PutOpenIDConnectProviderJWKS(provider.Arn, oidctest.JWKS(o.key)); err != nil {
		t.Fatalf("PutOpenIDConnectProviderJWKS: %v", err)
	}
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	srv := httptest.NewServer(iamauth.NewHandler(Token, o.Engine, log))
	t.Cleanup(srv.Close)
	o.URL = srv.URL
	return o
}

func (o *OpenIAM) now() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.clock
}

// Advance moves the OpenIAM clock (to expire sessions).
func (o *OpenIAM) Advance(d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clock = o.clock.Add(d)
}

// Config is the openaws.iam config of a service using this OpenIAM (no
// cache, so expiry and policy changes apply at once).
func (o *OpenIAM) Config() iamauth.Config {
	return iamauth.Config{URL: o.URL, CacheSeconds: -1}
}

// Enforcement returns the OpenIAM enforcement of a service (mapper may be
// nil when only CheckKey / SigV4Verifier are used).
func (o *OpenIAM) Enforcement(service string, mapper iamauth.Mapper) *iamauth.Enforcement {
	if mapper == nil {
		mapper = func(*http.Request, []byte) (*iamauth.Target, error) { return nil, nil }
	}
	return iamauth.Setup(iamauth.Options{Token: Token, Config: o.Config(), Service: service, Account: Account, Map: mapper})
}

// Policy returns an identity policy allowing actions on every resource.
func Policy(actions ...string) string {
	quoted := make([]string, len(actions))
	for i, a := range actions {
		quoted[i] = `"` + a + `"`
	}
	return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[` + strings.Join(quoted, ",") + `],"Resource":"*"}]}`
}

// WebIdentityRole creates a role trusting the ServiceAccount
// namespace/serviceAccount of the OIDC provider, with an inline policy
// allowing actions, and returns its ARN.
func (o *OpenIAM) WebIdentityRole(t *testing.T, name, namespace, serviceAccount string, actions ...string) string {
	t.Helper()
	trust := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
		"Principal":{"Federated":"arn:aws:iam::` + Account + `:oidc-provider/` + issuerHost + `"},
		"Action":"sts:AssumeRoleWithWebIdentity","Condition":{
		"StringEquals":{"` + issuerHost + `:sub":"system:serviceaccount:` + namespace + `:` + serviceAccount + `"},
		"ForAllValues:StringEquals":{"` + issuerHost + `:aud":"` + audience + `"}}}]}`
	role, err := o.Engine.CreateRole(iam.CreateRoleInput{RoleName: name, AssumeRolePolicyDocument: trust})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if len(actions) > 0 {
		if err := o.Engine.PutInlinePolicy(iam.KindRole, name, "access", Policy(actions...)); err != nil {
			t.Fatalf("PutRolePolicy: %v", err)
		}
	}
	return role.Arn
}

// AssumeRoleWithWebIdentity exchanges a ServiceAccount token of
// namespace/serviceAccount for temporary credentials of roleARN (what the
// AWS SDKs do with AWS_ROLE_ARN and AWS_WEB_IDENTITY_TOKEN_FILE). policy is
// an optional session policy.
func (o *OpenIAM) AssumeRoleWithWebIdentity(t *testing.T, roleARN, namespace, serviceAccount, policy string) Credentials {
	t.Helper()
	token := o.key.Sign(oidctest.Claims("https://"+issuerHost, namespace, serviceAccount, audience, o.now()))
	res, err := o.Engine.AssumeRoleWithWebIdentity(context.Background(), iam.AssumeRoleWithWebIdentityInput{
		RoleArn: roleARN, RoleSessionName: "session-" + serviceAccount, WebIdentityToken: token, Policy: policy,
	}, nil)
	if err != nil {
		t.Fatalf("AssumeRoleWithWebIdentity: %v", err)
	}
	c := res.Credentials
	return Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken}
}

// Session creates a web identity role named role allowing actions and
// returns temporary credentials of it.
func (o *OpenIAM) Session(t *testing.T, role string, actions ...string) Credentials {
	t.Helper()
	arn := o.WebIdentityRole(t, role, "monitoring", role, actions...)
	return o.AssumeRoleWithWebIdentity(t, arn, "monitoring", role, "")
}

// Sign signs r (whose body is body) with SigV4 for service and region at the
// current time, like the AWS SDKs: X-Amz-Date, X-Amz-Content-Sha256 and,
// for temporary credentials, X-Amz-Security-Token.
func Sign(t *testing.T, r *http.Request, body []byte, c Credentials, service, region string) {
	t.Helper()
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	r.Header.Set("X-Amz-Content-Sha256", hash)
	setContentLength(r)
	if err := v4.NewSigner().SignHTTP(context.Background(), c.AWS(), r, hash, service, region, time.Now()); err != nil {
		t.Fatalf("SignHTTP: %v", err)
	}
}

// SignUnsignedPayload signs r with the UNSIGNED-PAYLOAD payload hash (gRPC
// metadata signatures).
func SignUnsignedPayload(t *testing.T, r *http.Request, c Credentials, service, region string) {
	t.Helper()
	r.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	setContentLength(r)
	if err := v4.NewSigner().SignHTTP(context.Background(), c.AWS(), r, "UNSIGNED-PAYLOAD", service, region, time.Now()); err != nil {
		t.Fatalf("SignHTTP: %v", err)
	}
}

// setContentLength mirrors the signed Content-Length in the header, as a
// server sees it (server-side requests built by httptest.NewRequest only set
// the ContentLength field). Clients ignore the header and send the field.
func setContentLength(r *http.Request) {
	if r.ContentLength > 0 && r.Header.Get("Content-Length") == "" {
		r.Header.Set("Content-Length", strconv.FormatInt(r.ContentLength, 10))
	}
}
