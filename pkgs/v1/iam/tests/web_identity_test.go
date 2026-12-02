package tests

import (
	"context"
	"crypto/sha1" //nolint:gosec // IAM OIDC thumbprints are SHA-1.
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/iam/oidctest"
)

const (
	issuerHost  = "k8s.example.com"
	issuer      = "https://" + issuerHost
	providerARN = "arn:aws:iam::123456789012:oidc-provider/" + issuerHost
	stsAudience = "sts.amazonaws.com"
	deployerSub = "system:serviceaccount:arc-runners:ci-deployer"
)

// trustFor returns a web identity trust policy for provider. conditions are
// extra condition operators; the audience is always pinned with
// ForAllValues:StringEquals so it never collides with a StringEquals block.
func trustFor(provider, host, conditions string) string {
	return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"` + provider + `"},
		"Action":"sts:AssumeRoleWithWebIdentity","Condition":{` + conditions + `,
		"ForAllValues:StringEquals":{"` + host + `:aud":"sts.amazonaws.com"}}}]}`
}

// webIdentityFixture registers the provider with uploaded keys and a role
// trusting the ci-deployer ServiceAccount.
func webIdentityFixture(t *testing.T, key *oidctest.Key) *fixture {
	t.Helper()
	f := newFixture(t)
	p, err := f.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: issuer, ClientIDList: []string{stsAudience}})
	require.NoError(t, err)
	require.Equal(t, providerARN, p.Arn)
	require.NoError(t, f.engine.PutOpenIDConnectProviderJWKS(providerARN, oidctest.JWKS(key)))
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "ci-deployer", MaxSessionDuration: 14400,
		AssumeRolePolicyDocument: trustFor(providerARN, issuerHost, `"StringEquals":{"`+issuerHost+`:sub":"`+deployerSub+`"}`)})
	require.NoError(t, err)
	return f
}

func assume(f *fixture, token string) (*iam.WebIdentityRole, error) {
	return f.engine.AssumeRoleWithWebIdentity(context.Background(), iam.AssumeRoleWithWebIdentityInput{
		RoleArn: "arn:aws:iam::123456789012:role/ci-deployer", RoleSessionName: "run-1", WebIdentityToken: token,
	}, nil)
}

func TestOIDCProviderLifecycle(t *testing.T) {
	f := newFixture(t)
	p, err := f.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: issuer + "/", ClientIDList: []string{"a", "a"},
		ThumbprintList: []string{strings.Repeat("AB", 20)}, Tags: []iam.Tag{{Key: "env", Value: "prod"}}})
	require.NoError(t, err)
	assert.Equal(t, issuerHost, p.Url)
	assert.Equal(t, []string{"a"}, p.ClientIDList)
	assert.Equal(t, []string{strings.Repeat("ab", 20)}, p.ThumbprintList)

	assert.Equal(t, "EntityAlreadyExists", code(t, func() error {
		_, err := f.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: issuer})
		return err
	}()))
	assert.Equal(t, "ValidationError", code(t, func() error {
		_, err := f.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: "http://insecure.example.com"})
		return err
	}()))
	assert.Equal(t, "ValidationError", code(t, func() error {
		_, err := f.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: "https://x.example.com", ThumbprintList: []string{"nothex"}})
		return err
	}()))

	require.NoError(t, f.engine.AddClientIDToOpenIDConnectProvider(providerARN, "b"))
	require.NoError(t, f.engine.RemoveClientIDFromOpenIDConnectProvider(providerARN, "a"))
	require.NoError(t, f.engine.UpdateOpenIDConnectProviderThumbprint(providerARN, []string{strings.Repeat("cd", 20)}))
	require.NoError(t, f.engine.TagOpenIDConnectProvider(providerARN, []iam.Tag{{Key: "team", Value: "infra"}}))
	require.NoError(t, f.engine.UntagOpenIDConnectProvider(providerARN, []string{"env"}))
	p, err = f.engine.GetOpenIDConnectProvider(providerARN)
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, p.ClientIDList)
	assert.Equal(t, []string{strings.Repeat("cd", 20)}, p.ThumbprintList)
	assert.Equal(t, []iam.Tag{{Key: "team", Value: "infra"}}, p.Tags)

	list, err := f.engine.ListOpenIDConnectProviders()
	require.NoError(t, err)
	require.Len(t, list, 1)

	require.NoError(t, f.engine.DeleteOpenIDConnectProvider(providerARN))
	assert.Equal(t, "NoSuchEntity", code(t, func() error { _, err := f.engine.GetOpenIDConnectProvider(providerARN); return err }()))
	assert.Equal(t, "InvalidInput", code(t, func() error {
		_, err := f.engine.GetOpenIDConnectProvider("arn:aws:iam::123456789012:role/x")
		return err
	}()))
}

func TestPutOpenIDConnectProviderJWKSValidation(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: issuer, ClientIDList: []string{stsAudience}})
	require.NoError(t, err)
	put := func(doc string) string {
		err := f.engine.PutOpenIDConnectProviderJWKS(providerARN, doc)
		if err == nil {
			return ""
		}
		return iam.AsError(err).Code
	}
	assert.Equal(t, "", put(oidctest.JWKS(oidctest.NewRSAKey("r"), oidctest.NewECKey("e"))))
	assert.Equal(t, "", put(""), "an empty document removes the keys")
	for name, doc := range map[string]string{
		"not json":        `{`,
		"no keys":         `{"keys":[]}`,
		"no kid":          `{"keys":[{"kty":"EC","crv":"P-256","x":"AA","y":"AA"}]}`,
		"symmetric":       `{"keys":[{"kty":"oct","kid":"s","k":"c2VjcmV0"}]}`,
		"small rsa":       `{"keys":[{"kty":"RSA","kid":"r","n":"AQAB","e":"AQAB"}]}`,
		"wrong curve":     `{"keys":[{"kty":"EC","kid":"e","crv":"P-384","x":"AA","y":"AA"}]}`,
		"point off curve": `{"keys":[{"kty":"EC","kid":"e","crv":"P-256","x":"AQ","y":"AQ"}]}`,
		"too many keys":   `{"keys":[` + strings.Repeat(`{"kty":"EC","kid":"e"},`, 10) + `{"kty":"EC","kid":"e"}]}`,
	} {
		assert.Equal(t, "InvalidInput", put(doc), name)
	}
	assert.Equal(t, "NoSuchEntity", code(t, f.engine.PutOpenIDConnectProviderJWKS("arn:aws:iam::123456789012:oidc-provider/missing", "")))
}

func TestAssumeRoleWithWebIdentity(t *testing.T) {
	for _, key := range []*oidctest.Key{oidctest.NewRSAKey("rsa-1"), oidctest.NewECKey("ec-1")} {
		t.Run(key.Alg(), func(t *testing.T) {
			f := webIdentityFixture(t, key)
			out, err := assume(f, key.Sign(oidctest.Claims(issuer, "arc-runners", "ci-deployer", stsAudience, f.now)))
			require.NoError(t, err)
			assert.Equal(t, "arn:aws:sts::123456789012:assumed-role/ci-deployer/run-1", out.AssumedRoleArn)
			assert.Equal(t, deployerSub, out.SubjectFromWebIdentityToken)
			assert.Equal(t, issuerHost, out.Provider)
			assert.Equal(t, stsAudience, out.Audience)
			assert.Regexp(t, `^ASIA`, out.Credentials.AccessKeyID)
			assert.Equal(t, f.now.Add(time.Hour), out.Credentials.Expiration)

			p, err := f.engine.Resolve(out.Credentials.AccessKeyID, out.Credentials.SessionToken)
			require.NoError(t, err)
			assert.Equal(t, iampolicy.TypeAssumedRole, p.Identity.Type)
			assert.Equal(t, out.AssumedRoleArn, p.Identity.ARN)
		})
	}
}

func TestAssumeRoleWithWebIdentityRejectsBadTokens(t *testing.T) {
	key := oidctest.NewRSAKey("k1")
	other := oidctest.NewRSAKey("k1")
	f := webIdentityFixture(t, key)
	claims := func(mut func(c map[string]any)) map[string]any {
		c := oidctest.Claims(issuer, "arc-runners", "ci-deployer", stsAudience, f.now)
		if mut != nil {
			mut(c)
		}
		return c
	}
	valid := key.Sign(claims(nil))
	parts := strings.Split(valid, ".")

	cases := map[string]struct {
		token string
		code  string
	}{
		"not a jwt":         {"abcd.efgh", "InvalidIdentityToken"},
		"too large":         {strings.Repeat("a", 17<<10), "ValidationError"},
		"alg none":          {key.SignWithHeader(map[string]any{"alg": "none", "kid": "k1"}, claims(nil)), "InvalidIdentityToken"},
		"alg HS256":         {key.SignWithHeader(map[string]any{"alg": "HS256", "kid": "k1"}, claims(nil)), "InvalidIdentityToken"},
		"alg mismatch":      {key.SignWithHeader(map[string]any{"alg": "ES256", "kid": "k1"}, claims(nil)), "InvalidIdentityToken"},
		"no kid":            {key.SignWithHeader(map[string]any{"alg": "RS256"}, claims(nil)), "InvalidIdentityToken"},
		"unknown kid":       {key.SignWithHeader(map[string]any{"alg": "RS256", "kid": "other"}, claims(nil)), "InvalidIdentityToken"},
		"bad signature":     {other.Sign(claims(nil)), "InvalidIdentityToken"},
		"tampered claims":   {parts[0] + "." + strings.Split(key.Sign(claims(func(c map[string]any) { c["sub"] = "x" })), ".")[1] + "." + parts[2], "InvalidIdentityToken"},
		"unknown issuer":    {key.Sign(claims(func(c map[string]any) { c["iss"] = "https://evil.example.com" })), "InvalidIdentityToken"},
		"wrong audience":    {key.Sign(claims(func(c map[string]any) { c["aud"] = "other" })), "InvalidIdentityToken"},
		"no sub":            {key.Sign(claims(func(c map[string]any) { delete(c, "sub") })), "InvalidIdentityToken"},
		"no exp":            {key.Sign(claims(func(c map[string]any) { delete(c, "exp") })), "InvalidIdentityToken"},
		"expired":           {key.Sign(claims(func(c map[string]any) { c["exp"] = f.now.Add(-2 * time.Minute).Unix() })), "ExpiredTokenException"},
		"not yet valid":     {key.Sign(claims(func(c map[string]any) { c["nbf"] = f.now.Add(5 * time.Minute).Unix() })), "InvalidIdentityToken"},
		"issued in future":  {key.Sign(claims(func(c map[string]any) { c["iat"] = f.now.Add(5 * time.Minute).Unix() })), "InvalidIdentityToken"},
		"lifetime over 24h": {key.Sign(claims(func(c map[string]any) { c["exp"] = f.now.Add(25 * time.Hour).Unix() })), "InvalidIdentityToken"},
		"wrong subject":     {key.Sign(oidctest.Claims(issuer, "default", "default", stsAudience, f.now)), "AccessDenied"},
	}
	for name, tc := range cases {
		_, err := assume(f, tc.token)
		if assert.Error(t, err, name) {
			assert.Equal(t, tc.code, iam.AsError(err).Code, name)
		}
	}

	// Within the 60 s clock skew the token is still accepted.
	_, err := assume(f, key.Sign(claims(func(c map[string]any) { c["exp"] = f.now.Add(-30 * time.Second).Unix() })))
	require.NoError(t, err)
}

func TestAssumeRoleWithWebIdentityTrustConditionsAndDuration(t *testing.T) {
	key := oidctest.NewECKey("k")
	f := webIdentityFixture(t, key)
	_, err := f.engine.CreateRole(iam.CreateRoleInput{RoleName: "runners",
		AssumeRolePolicyDocument: trustFor(providerARN, issuerHost, `"StringLike":{"`+issuerHost+`:sub":"system:serviceaccount:arc-runners:*"},
		"ForAnyValue:StringEquals":{"`+issuerHost+`:kubernetes.io/namespace":["arc-runners"]}`)})
	require.NoError(t, err)
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "other-provider",
		AssumeRolePolicyDocument: trustFor("arn:aws:iam::123456789012:oidc-provider/other.example.com", issuerHost, `"StringLike":{"`+issuerHost+`:sub":"*"}`)})
	require.NoError(t, err)
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "aws-trust", AssumeRolePolicyDocument: trustRoot})
	require.NoError(t, err)

	call := func(role string, ns, sa string, duration int) error {
		_, err := f.engine.AssumeRoleWithWebIdentity(context.Background(), iam.AssumeRoleWithWebIdentityInput{
			RoleArn: "arn:aws:iam::123456789012:role/" + role, RoleSessionName: "s1", DurationSeconds: duration,
			WebIdentityToken: key.Sign(oidctest.Claims(issuer, ns, sa, stsAudience, f.now)),
		}, nil)
		return err
	}
	require.NoError(t, call("runners", "arc-runners", "any-runner", 0))
	assert.Equal(t, "AccessDenied", code(t, call("runners", "default", "any-runner", 0)))
	assert.Equal(t, "AccessDenied", code(t, call("other-provider", "arc-runners", "x", 0)))
	assert.Equal(t, "AccessDenied", code(t, call("aws-trust", "arc-runners", "x", 0)))
	assert.Equal(t, "AccessDenied", code(t, call("missing", "arc-runners", "x", 0)))

	require.NoError(t, call("ci-deployer", "arc-runners", "ci-deployer", 14400))
	assert.Equal(t, "ValidationError", code(t, call("ci-deployer", "arc-runners", "ci-deployer", 14401)))
	assert.Equal(t, "ValidationError", code(t, call("ci-deployer", "arc-runners", "ci-deployer", 899)))
	assert.Equal(t, "ValidationError", code(t, call("runners", "arc-runners", "x", 7200)), "runners has the default 1h maximum")
}

func TestAssumeRoleWithWebIdentitySessionPolicyAndRateLimit(t *testing.T) {
	key := oidctest.NewRSAKey("k")
	f := webIdentityFixture(t, key)
	require.NoError(t, f.engine.PutInlinePolicy(iam.KindRole, "ci-deployer", "sqs", sqsAll))
	out, err := f.engine.AssumeRoleWithWebIdentity(context.Background(), iam.AssumeRoleWithWebIdentityInput{
		RoleArn: "arn:aws:iam::123456789012:role/ci-deployer", RoleSessionName: "s1",
		WebIdentityToken: key.Sign(oidctest.Claims(issuer, "arc-runners", "ci-deployer", stsAudience, f.now)),
		Policy:           `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:SendMessage","Resource":"*"}]}`,
	}, nil)
	require.NoError(t, err)
	assert.Positive(t, out.PackedPolicySize)
	p, err := f.engine.Resolve(out.Credentials.AccessKeyID, out.Credentials.SessionToken)
	require.NoError(t, err)
	assert.True(t, evaluate(t, p.Identity, "sqs:SendMessage", "arn:aws:sqs:us-east-1:123456789012:q"))
	assert.False(t, evaluate(t, p.Identity, "sqs:DeleteQueue", "arn:aws:sqs:us-east-1:123456789012:q"))

	limited := iam.New(memory.New(), iam.Options{AccountID: account, RootCredentials: credentials.NewMemoryCredentialStore(),
		Now: func() time.Time { return f.now }, WebIdentityRateLimit: 2})
	f.engine = limited
	_, err = limited.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: issuer, ClientIDList: []string{stsAudience}})
	require.NoError(t, err)
	require.NoError(t, limited.PutOpenIDConnectProviderJWKS(providerARN, oidctest.JWKS(key)))
	_, err = limited.CreateRole(iam.CreateRoleInput{RoleName: "ci-deployer",
		AssumeRolePolicyDocument: trustFor(providerARN, issuerHost, `"StringEquals":{"`+issuerHost+`:sub":"`+deployerSub+`"}`)})
	require.NoError(t, err)
	token := key.Sign(oidctest.Claims(issuer, "arc-runners", "ci-deployer", stsAudience, f.now))
	for range 2 {
		_, err = assume(f, token)
		require.NoError(t, err)
	}
	_, err = assume(f, token)
	assert.Equal(t, "Throttling", code(t, err))
	f.now = f.now.Add(61 * time.Second)
	_, err = assume(f, key.Sign(oidctest.Claims(issuer, "arc-runners", "ci-deployer", stsAudience, f.now)))
	require.NoError(t, err)
}

// TestAssumeRoleWithWebIdentityFetchesDiscovery serves the discovery document
// and JWKS over TLS with a self-signed certificate, trusted through the
// provider thumbprint like AWS.
func TestAssumeRoleWithWebIdentityFetchesDiscovery(t *testing.T) {
	key := oidctest.NewRSAKey("k1")
	rotated := oidctest.NewRSAKey("k2")
	var keys atomic.Pointer[string]
	jwks := oidctest.JWKS(key)
	keys.Store(&jwks)
	var fetches atomic.Int32
	var srvURL string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = w.Write([]byte(`{"issuer":"` + srvURL + `","jwks_uri":"` + srvURL + `/openid/v1/jwks"}`))
		case "/openid/v1/jwks":
			fetches.Add(1)
			_, _ = w.Write([]byte(*keys.Load()))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL
	host := strings.TrimPrefix(srv.URL, "https://")
	arn := "arn:aws:iam::123456789012:oidc-provider/" + host
	sum := sha1.Sum(srv.Certificate().Raw) //nolint:gosec // AWS thumbprint format.

	now := time.Now().UTC().Truncate(time.Second)
	engine := iam.New(memory.New(), iam.Options{AccountID: account, RootCredentials: credentials.NewMemoryCredentialStore(),
		Now: func() time.Time { return now }, OIDCRootCAs: x509.NewCertPool()})
	_, err := engine.CreateRole(iam.CreateRoleInput{RoleName: "ci-deployer",
		AssumeRolePolicyDocument: trustFor(arn, host, `"StringEquals":{"`+host+`:sub":"`+deployerSub+`"}`)})
	require.NoError(t, err)
	exchange := func(k *oidctest.Key) error {
		_, err := engine.AssumeRoleWithWebIdentity(context.Background(), iam.AssumeRoleWithWebIdentityInput{
			RoleArn: "arn:aws:iam::123456789012:role/ci-deployer", RoleSessionName: "s1",
			WebIdentityToken: k.Sign(oidctest.Claims(srv.URL, "arc-runners", "ci-deployer", stsAudience, now)),
		}, iampolicy.Context{})
		return err
	}

	// Without a matching thumbprint the self-signed issuer is not trusted.
	_, err = engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{Url: srv.URL, ClientIDList: []string{stsAudience},
		ThumbprintList: []string{strings.Repeat("00", 20)}})
	require.NoError(t, err)
	assert.Equal(t, "IDPCommunicationError", code(t, exchange(key)))

	require.NoError(t, engine.UpdateOpenIDConnectProviderThumbprint(arn, []string{hex.EncodeToString(sum[:])}))
	require.NoError(t, exchange(key))
	require.NoError(t, exchange(key))
	assert.EqualValues(t, 1, fetches.Load(), "keys are cached")

	// Key rotation: an unknown kid triggers a refetch, at most once a minute.
	rotatedJWKS := oidctest.JWKS(key, rotated)
	keys.Store(&rotatedJWKS)
	now = now.Add(61 * time.Second)
	require.NoError(t, exchange(rotated))
	assert.EqualValues(t, 2, fetches.Load())
	assert.Equal(t, "InvalidIdentityToken", code(t, exchange(oidctest.NewRSAKey("k3"))))
	assert.EqualValues(t, 2, fetches.Load(), "refetches are rate limited")

	// Uploaded keys take precedence over discovery.
	require.NoError(t, engine.PutOpenIDConnectProviderJWKS(arn, oidctest.JWKS(rotated)))
	assert.Equal(t, "InvalidIdentityToken", code(t, exchange(key)))
	require.NoError(t, exchange(rotated))
}
