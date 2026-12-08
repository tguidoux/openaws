package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/iam/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestPagesRender(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	creds := credentials.NewMemoryCredentialStore()
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012", RootCredentials: creds})
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, creds, "http://localhost:9380", "us-east-1", "123456789012", true, log))
	for path, want := range map[string]string{
		"/": "<h1>Dashboard</h1>", "/users": "alice", "/users/alice": "alice", "/groups": "Groups", "/roles": "Roles",
		"/policies": "AdministratorAccess", "/simulator": "Simulator", "/credentials": "Credentials", "/metrics": "Metrics",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}

func TestAttachPolicyFromUI(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012"})
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9380", "us-east-1", "123456789012", false, log))

	form := url.Values{"arn": {"arn:aws:iam::aws:policy/ReadOnlyAccess"}}
	req := httptest.NewRequest(http.MethodPost, "/users/alice/attach", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://"+req.Host)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusSeeOther, rec.Code)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/alice", nil))
	assert.Contains(t, rec.Body.String(), "ReadOnlyAccess")
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}

func TestIdentityProvidersFromUI(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012"})
	srv := openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9380", "us-east-1", "123456789012", false, log))
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://"+req.Host)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	get := func(path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}
	const arn = "arn:aws:iam::123456789012:oidc-provider/k8s.example.com"

	assert.Contains(t, get("/identity-providers"), "No identity providers yet")
	rec := post("/identity-providers", url.Values{"url": {"https://k8s.example.com"}, "audiences": {"sts.amazonaws.com"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "success=")

	body := get("/identity-provider?arn=" + url.QueryEscape(arn))
	assert.Contains(t, body, "Fetched from")
	assert.Contains(t, body, "k8s.example.com:sub")

	jwks := `{"keys":[{"kty":"EC","kid":"k","crv":"P-256","x":"MKBCTNIcKUSDii11ySs3526iDZ8AiTo7Tu6KPAqv7D4","y":"4Etl6SRW2YiLUrN5vfvVHuhp7x8PxltmWWlbbM4IFyM"}]}`
	rec = post("/identity-provider/jwks", url.Values{"arn": {arn}, "jwks": {jwks}})
	assert.Contains(t, rec.Header().Get("Location"), "success=")
	p, err := engine.GetOpenIDConnectProvider(arn)
	require.NoError(t, err)
	assert.NotEmpty(t, p.JWKS)

	rec = post("/identity-provider/jwks", url.Values{"arn": {arn}, "jwks": {`{"keys":[{"kty":"oct","kid":"s","k":"eA"}]}`}})
	assert.Contains(t, rec.Header().Get("Location"), "error=")

	post("/identity-provider/update", url.Values{"arn": {arn}, "audiences": {"sts.amazonaws.com, other"}})
	p, err = engine.GetOpenIDConnectProvider(arn)
	require.NoError(t, err)
	assert.Equal(t, []string{"sts.amazonaws.com", "other"}, p.ClientIDList)

	post("/identity-provider/delete", url.Values{"arn": {arn}})
	_, err = engine.GetOpenIDConnectProvider(arn)
	require.Error(t, err)
}

// TestTerraformPage checks that the Terraform tab points the provider at this
// server and shows examples/iam/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	creds := credentials.NewMemoryCredentialStore()
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012", RootCredentials: creds})
	srv := openUI(ui.NewServer(0, engine, creds, "http://localhost:9380", "us-east-1", "123456789012", false,
		logger.New("test", logger.UncontextualLoggerType, slog.LevelError)))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/terraform", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `iam = &#34;http://localhost:9380&#34;`)
	assert.Contains(t, body, `sts = &#34;http://localhost:9380&#34;`)
	assert.Contains(t, body, `aws_iam_role`)
}

// TestBulkDeleteFromUI selects rows on a list page and deletes them in one
// request: the rows that can be deleted go, the ones that cannot are
// reported, and an empty selection is rejected.
func TestBulkDeleteFromUI(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012"})
	for _, name := range []string{"alice", "bob", "carol"} {
		_, err := engine.CreateUser(iam.CreateUserInput{UserName: name})
		require.NoError(t, err)
	}
	// bob still has an access key and cannot be deleted.
	_, err := engine.CreateAccessKey("bob")
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9380", "us-east-1", "123456789012", false, log))
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://"+req.Host)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// The list page renders a checkbox per row and the bulk form.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
	body := rec.Body.String()
	assert.Contains(t, body, `action="/users/bulk" data-bulk`)
	assert.Contains(t, body, `name="ids" value="alice"`)
	assert.Contains(t, body, `data-select-all`)

	// Nothing selected: the form is rejected.
	rec = post("/users/bulk", url.Values{"action": {"delete"}})
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "error=select+at+least+one+row")

	// alice and bob are selected: alice is deleted, bob is reported.
	rec = post("/users/bulk", url.Values{"action": {"delete"}, "ids": {"alice", "bob", "alice"}})
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "1 user deleted. 1 not deleted: bob:", loc.Query().Get("error")[:len("1 user deleted. 1 not deleted: bob:")])

	users, _, err := engine.ListUsers("", iam.Page{})
	require.NoError(t, err)
	names := make([]string, len(users))
	for i, u := range users {
		names[i] = u.UserName
	}
	assert.Equal(t, []string{"bob", "carol"}, names)
}
