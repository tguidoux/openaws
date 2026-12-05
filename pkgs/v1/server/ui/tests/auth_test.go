package tests

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

const token = "shared-openaws-token"

func newServer(t *testing.T, store credentials.CredentialStore) *ui.Server {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		p, _ := ui.PrincipalFromContext(r.Context())
		_, _ = w.Write([]byte("home of " + p.Name))
	})
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	ui.NewCredentialHandler(store, log, "http://api", "us-east-1", "123456789012",
		func(w http.ResponseWriter, _ *ui.CredentialsPage) { _, _ = w.Write([]byte("credentials")) }).RegisterRoutes(mux)
	return ui.NewServer(0, mux, nil)
}

func do(h http.Handler, method, path string, form url.Values, mutate func(*http.Request)) *httptest.ResponseRecorder {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Origin", "http://"+req.Host)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUIDeniesEverythingUntilAuthIsConfigured(t *testing.T) {
	h := newServer(t, credentials.NewMemoryCredentialStore()).Handler()
	assert.Equal(t, http.StatusServiceUnavailable, do(h, http.MethodGet, "/", nil, nil).Code)
	assert.Equal(t, http.StatusServiceUnavailable, do(h, http.MethodPost, "/credentials", url.Values{"label": {"x"}}, nil).Code)
}

func TestUIRequiresSignIn(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	h := newServer(t, store).SetAuth(ui.Auth{Service: "sqs", Authenticate: ui.CredentialStoreAuthenticator(store)}).Handler()

	rec := do(h, http.MethodGet, "/credentials", nil, nil)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/login?next=%2Fcredentials", rec.Header().Get("Location"))

	rec = do(h, http.MethodPost, "/credentials", url.Values{"label": {"backdoor"}}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "an unauthenticated client cannot create access keys")
	creds, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, creds)

	assert.Equal(t, http.StatusUnauthorized, do(h, http.MethodGet, "/api/credentials", nil, nil).Code)
	assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/login", nil, nil).Code)
	assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/static/app.js", nil, nil).Code)
}

func TestUISignInWithAccessKeys(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	cred, err := store.Create("admin", "us-east-1", "123456789012")
	require.NoError(t, err)
	h := newServer(t, store).SetAuth(ui.Auth{Service: "sqs", Authenticate: ui.CredentialStoreAuthenticator(store)}).Handler()

	rec := do(h, http.MethodPost, "/login", url.Values{"accessKeyId": {cred.AccessKeyID}, "secretAccessKey": {"wrong"}}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Empty(t, rec.Result().Cookies())

	rec = do(h, http.MethodPost, "/login", url.Values{
		"accessKeyId": {cred.AccessKeyID}, "secretAccessKey": {cred.SecretAccessKey}, "next": {"//evil.example/"},
	}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/", rec.Header().Get("Location"), "post-sign-in redirects stay on the UI")
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	session := cookies[0]
	assert.True(t, session.HttpOnly)

	withSession := func(r *http.Request) { r.AddCookie(session) }
	rec = do(h, http.MethodGet, "/", nil, withSession)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), cred.AccessKeyID)
	assert.Equal(t, http.StatusOK, do(h, http.MethodPost, "/credentials", url.Values{"label": {"new"}}, withSession).Code)

	rec = do(h, http.MethodPost, "/logout", nil, withSession)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, http.StatusSeeOther, do(h, http.MethodGet, "/", nil, withSession).Code, "the session ends on logout")
}

func TestUIAcceptsTheOpenAWSToken(t *testing.T) {
	h := newServer(t, credentials.NewMemoryCredentialStore()).SetAuth(ui.Auth{Service: "sqs", Tokens: []string{"", token}}).Handler()
	bearer := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+v) }
	}
	assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/", nil, bearer(token)).Code)
	rec := do(h, http.MethodGet, "/", nil, bearer("wrong"))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "openaws.token does not match", "a console with another token gets a clear explanation")
	assert.Equal(t, http.StatusCreated, do(h, http.MethodPost, "/items", url.Values{}, bearer(token)).Code)

	empty := newServer(t, credentials.NewMemoryCredentialStore()).SetAuth(ui.Auth{Service: "sqs"}).Handler()
	assert.Equal(t, http.StatusUnauthorized, do(empty, http.MethodGet, "/", nil, bearer("")).Code, "no token configured, no token sign-in")
}

func TestUICredentialsRequireARootPrincipal(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	auth := func(_ context.Context, _ *http.Request, id, secret string) (ui.Principal, error) {
		if id == "AKIAUSER" && secret == "s" {
			return ui.Principal{Name: "arn:aws:iam::123456789012:user/alice"}, nil
		}
		return ui.Principal{}, ui.ErrInvalidLogin
	}
	h := newServer(t, store).SetAuth(ui.Auth{Service: "iam", Authenticate: auth}).Handler()
	rec := do(h, http.MethodPost, "/login", url.Values{"accessKeyId": {"AKIAUSER"}, "secretAccessKey": {"s"}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	withSession := func(r *http.Request) { r.AddCookie(rec.Result().Cookies()[0]) }

	assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/", nil, withSession).Code)
	assert.Equal(t, http.StatusForbidden, do(h, http.MethodGet, "/credentials", nil, withSession).Code)
	assert.Equal(t, http.StatusForbidden, do(h, http.MethodPost, "/credentials", url.Values{"label": {"x"}}, withSession).Code)
	creds, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, creds)
}

func TestUIOpenWhenAuthIsDisabled(t *testing.T) {
	h := newServer(t, credentials.NewMemoryCredentialStore()).SetAuth(ui.Auth{Open: true}).Handler()
	assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/", nil, nil).Code)
}

func TestUIRejectsHostsOutsideTheAllowList(t *testing.T) {
	h := newServer(t, credentials.NewMemoryCredentialStore()).SetAuth(ui.Auth{
		Open: true, AllowedHosts: []string{"sqs", "localhost:9325", "*.openaws.example"},
	}).Handler()
	host := func(v string) func(*http.Request) { return func(r *http.Request) { r.Host = v } }
	for _, ok := range []string{"sqs", "sqs:9325", "localhost:9325", "SQS:1", "ui.openaws.example"} {
		assert.Equal(t, http.StatusOK, do(h, http.MethodGet, "/", nil, host(ok)).Code, ok)
	}
	for _, bad := range []string{"attacker.example", "localhost:80", "openaws.example.attacker", "openaws.example"} {
		assert.Equal(t, http.StatusMisdirectedRequest, do(h, http.MethodGet, "/", nil, host(bad)).Code, bad)
	}
	rebinding := func(r *http.Request) { r.Host = "attacker.example"; r.Header.Set("Origin", "http://attacker.example") }
	assert.Equal(t, http.StatusMisdirectedRequest, do(h, http.MethodPost, "/items", url.Values{}, rebinding).Code,
		"a DNS-rebinding page passes the Origin check but not the Host allow-list")
}

func TestUICredentialsExplainOpenIAMAndRefuseLocalKeys(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	var rendered *ui.CredentialsPage
	mux := http.NewServeMux()
	ui.NewCredentialHandler(store, log, "http://api", "us-east-1", "123456789012",
		func(w http.ResponseWriter, p *ui.CredentialsPage) {
			rendered = p
			_, _ = w.Write([]byte("credentials"))
		}).RegisterRoutes(mux)
	h := ui.NewServer(0, mux, nil).SetAuth(ui.Auth{
		Service: "sqs", Tokens: []string{token}, IAMManaged: true, Authenticate: ui.CredentialStoreAuthenticator(store),
	}).Handler()
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }

	require.Equal(t, http.StatusOK, do(h, http.MethodGet, "/credentials", nil, bearer).Code)
	require.NotNil(t, rendered)
	assert.True(t, rendered.IAMManaged, "the page explains that OpenIAM manages the keys")

	rec := do(h, http.MethodPost, "/credentials", url.Values{"label": {"unused"}}, bearer)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "error=OpenIAM+is+enabled")
	creds, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, creds, "no key the API would reject is created")

	login := do(h, http.MethodGet, "/login", nil, nil)
	assert.Contains(t, login.Body.String(), "OpenIAM access key")
}

func TestUICredentialsShowTheRedirectSource(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	var rendered *ui.CredentialsPage
	mux := http.NewServeMux()
	ui.NewCredentialHandler(store, log, "http://api", "us-east-1", "123456789012",
		func(w http.ResponseWriter, p *ui.CredentialsPage) { rendered = p }).RegisterRoutes(mux)
	h := ui.NewServer(0, mux, nil).SetAuth(ui.Auth{Service: "iam", Tokens: []string{token}}).Handler()
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }

	do(h, http.MethodGet, "/credentials?from=sqs", nil, bearer)
	assert.Equal(t, "sqs", rendered.RedirectedFrom)
	assert.False(t, rendered.IAMManaged)
	do(h, http.MethodGet, "/credentials?from=%3Cscript%3E", nil, bearer)
	assert.Empty(t, rendered.RedirectedFrom, "only plain service names are echoed")
}

func TestLLMDoc_PublicWithoutSignIn(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	s := newServer(t, store).SetAuth(ui.Auth{Service: "sqs", Authenticate: ui.CredentialStoreAuthenticator(store)})
	h := s.Handler()

	rec := do(h, http.MethodGet, "/llm.txt", nil, nil)
	assert.Equal(t, http.StatusSeeOther, rec.Code, "behind the sign-in until SetLLMDoc")

	s.SetLLMDoc([]byte("# Test\n"))
	for _, path := range []string{"/llm.txt", "/llms.txt"} {
		rec = do(h, http.MethodGet, path, nil, nil)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Equal(t, "# Test\n", rec.Body.String())
		assert.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
	}
	assert.Equal(t, http.StatusSeeOther, do(h, http.MethodGet, "/", nil, nil).Code, "other pages still need a sign-in")
}

func TestUISignInWithTemporaryCredentialsEndsWithThem(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	expires := time.Now().Add(10 * time.Minute)
	var gotToken string
	auth := func(_ context.Context, r *http.Request, id, secret string) (ui.Principal, error) {
		gotToken = ui.SessionToken(r)
		if id != "ASIAROLE" || secret != "s" || gotToken != "session" {
			return ui.Principal{}, ui.ErrInvalidLogin
		}
		return ui.Principal{Name: "arn:aws:sts::123456789012:assumed-role/admin/s", SessionToken: gotToken,
			Identity: &iampolicy.Identity{Expiration: &expires}}, nil
	}
	h := newServer(t, store).SetAuth(ui.Auth{Service: "sqs", Authenticate: auth}).Handler()

	page := do(h, http.MethodGet, "/login", nil, nil)
	assert.Contains(t, page.Body.String(), `name="sessionToken"`, "the sign-in form accepts a session token")

	rec := do(h, http.MethodPost, "/login", url.Values{"accessKeyId": {"ASIAROLE"}, "secretAccessKey": {"s"}, ui.SessionTokenField: {"session"}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	cookie := rec.Result().Cookies()[0]
	assert.LessOrEqual(t, cookie.MaxAge, 600, "the UI session ends when the temporary credentials expire")
	assert.Greater(t, cookie.MaxAge, 0)

	rec = do(h, http.MethodPost, "/login", url.Values{"accessKeyId": {"ASIAROLE"}, "secretAccessKey": {"s"}}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "missing session token")

	expires = time.Now().Add(-time.Minute)
	rec = do(h, http.MethodPost, "/login", url.Values{"accessKeyId": {"ASIAROLE"}, "secretAccessKey": {"s"}, ui.SessionTokenField: {"session"}}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "expired credentials")
}

func TestUICredentialStoreRejectsSessionToken(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	cred, err := store.Create("admin", "us-east-1", "123456789012")
	require.NoError(t, err)
	h := newServer(t, store).SetAuth(ui.Auth{Service: "sqs", Authenticate: ui.CredentialStoreAuthenticator(store)}).Handler()
	form := url.Values{"accessKeyId": {cred.AccessKeyID}, "secretAccessKey": {cred.SecretAccessKey}}
	assert.Equal(t, http.StatusSeeOther, do(h, http.MethodPost, "/login", form, nil).Code)
	form.Set(ui.SessionTokenField, "token")
	assert.Equal(t, http.StatusUnauthorized, do(h, http.MethodPost, "/login", form, nil).Code, "local keys are long-term")
}

func TestSetPublicServesGETWithoutSignIn(t *testing.T) {
	srv := newServer(t, credentials.NewMemoryCredentialStore())
	srv.SetAuth(ui.Auth{Service: "svc", Authenticate: ui.CredentialStoreAuthenticator(credentials.NewMemoryCredentialStore())})
	srv.SetPublic("/shared/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, signedIn := ui.PrincipalFromContext(r.Context())
		assert.False(t, signedIn)
		_, _ = w.Write([]byte("public " + r.URL.Path))
	}))
	rec := do(srv.Handler(), http.MethodGet, "/shared/abc", nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "public /shared/abc", rec.Body.String())
	assert.NotEmpty(t, rec.Header().Get("Content-Security-Policy"))

	rec = do(srv.Handler(), http.MethodPost, "/shared/abc", url.Values{}, nil)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = do(srv.Handler(), http.MethodGet, "/", nil, nil)
	assert.Equal(t, http.StatusSeeOther, rec.Code, "other pages still require a sign-in")
}
