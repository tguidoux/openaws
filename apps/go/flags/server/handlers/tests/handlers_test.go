package tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/flags/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

type api struct {
	t *testing.T
	h http.Handler
}

func newAPI(t *testing.T, opts handlers.Options) *api {
	t.Helper()
	engine, err := flags.New(memory.New(), flags.Options{Region: "us-east-1", AccountID: "123456789012", Secret: []byte("s")})
	require.NoError(t, err)
	return &api{t: t, h: handlers.NewHandler(engine, logger.New("test", logger.UncontextualLoggerType), opts)}
}

func (a *api) do(method, path string, body any, headers ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	var reader *bytes.Reader
	switch b := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(b))
	default:
		data, err := json.Marshal(b)
		require.NoError(a.t, err)
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

// seed creates app "shop", env "prod" and feature flag profile "flags".
func (a *api) seed() {
	a.t.Helper()
	rec := a.do("POST", "/applications", map[string]any{"Name": "shop"})
	require.Equal(a.t, http.StatusCreated, rec.Code, rec.Body.String())
	app := decode(a.t, rec)["Id"].(string)
	require.Equal(a.t, http.StatusCreated, a.do("POST", "/applications/"+app+"/environments", map[string]any{"Name": "prod"}).Code)
	require.Equal(a.t, http.StatusCreated, a.do("POST", "/applications/"+app+"/configurationprofiles",
		map[string]any{"Name": "flags", "LocationUri": "hosted", "Type": "AWS.AppConfig.FeatureFlags"}).Code)
}

func TestErrors_RestJSONShape(t *testing.T) {
	a := newAPI(t, handlers.Options{})
	rec := a.do("GET", "/applications/missing", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "ResourceNotFoundException", rec.Header().Get("X-Amzn-ErrorType"))
	body := decode(t, rec)
	assert.Equal(t, "Application missing not found", body["Message"])
	assert.Equal(t, "Application", body["ResourceName"])

	rec = a.do("POST", "/applications", "{not json")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BadRequestException", rec.Header().Get("X-Amzn-ErrorType"))

	rec = a.do("GET", "/nope", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "UnknownOperationException", rec.Header().Get("X-Amzn-ErrorType"))

	rec = a.do("GET", "/applications?max_results=x", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestHostedVersion_HeadersAndRawBody(t *testing.T) {
	a := newAPI(t, handlers.Options{})
	app := decode(t, a.do("POST", "/applications", map[string]any{"Name": "x"}))["Id"].(string)
	p := decode(t, a.do("POST", "/applications/"+app+"/configurationprofiles", map[string]any{"Name": "cfg", "LocationUri": "hosted"}))["Id"].(string)
	path := "/applications/" + app + "/configurationprofiles/" + p + "/hostedconfigurationversions"

	rec := a.do("POST", path, "timeout: 5", "Content-Type", "application/x-yaml", "Description", "yaml", "VersionLabel", "v1")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "1", rec.Header().Get("Version-Number"))
	assert.Equal(t, "application/x-yaml", rec.Header().Get("Content-Type"))
	assert.Equal(t, "timeout: 5", rec.Body.String())

	rec = a.do("POST", path, "x", "Content-Type", "text/plain", "Latest-Version-Number", "0")
	assert.Equal(t, http.StatusConflict, rec.Code)

	rec = a.do("GET", path+"/1", nil)
	assert.Equal(t, "v1", rec.Header().Get("VersionLabel"))
	assert.Equal(t, "timeout: 5", rec.Body.String())
}

func TestDeleteStrategy_AcceptsAWSTypoPath(t *testing.T) {
	a := newAPI(t, handlers.Options{})
	s := decode(t, a.do("POST", "/deploymentstrategies", map[string]any{"Name": "s", "DeploymentDurationInMinutes": 1, "GrowthFactor": 50}))
	rec := a.do("DELETE", "/deployementstrategies/"+s["Id"].(string), nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
}

func TestExtensions_ToggleDeployEvaluate(t *testing.T) {
	a := newAPI(t, handlers.Options{})
	a.seed()
	base := "/openflags/v1/applications/shop/profiles/flags/flags"

	rec := a.do("PUT", base+"/checkout", map[string]any{
		"definition": map[string]any{"name": "Checkout", "_openflags": map[string]any{"rules": []any{
			map[string]any{"id": "beta", "type": "force", "condition": map[string]any{"plan": "beta"}, "value": map[string]any{"enabled": true}},
		}}},
		"value": map[string]any{"enabled": false},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1.0, decode(t, rec)["versionNumber"])

	rec = a.do("POST", base+"/checkout/toggle", map[string]any{"enabled": true, "deploy": true})
	assert.Equal(t, http.StatusBadRequest, rec.Code, "deploy needs an environment")

	rec = a.do("POST", base+"/checkout/toggle", map[string]any{"enabled": false, "environment": "prod", "deploy": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	out := decode(t, rec)
	assert.Equal(t, 2.0, out["versionNumber"])
	assert.Equal(t, "COMPLETE", out["deployment"].(map[string]any)["State"])

	rec = a.do("POST", "/openflags/v1/evaluate", map[string]any{
		"application": "shop", "environment": "prod", "profile": "flags", "attributes": map[string]any{"id": "u1", "plan": "beta"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	flag := decode(t, rec)["flags"].(map[string]any)["checkout"].(map[string]any)
	assert.Equal(t, true, flag["enabled"])
	assert.Equal(t, "beta", flag["ruleId"])

	rec = a.do("POST", "/openflags/v1/evaluate", map[string]any{"application": "shop"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = a.do("GET", base, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, decode(t, rec)["document"].(map[string]any)["flags"], "checkout")

	rec = a.do("GET", "/openflags/v1/applications/shop/profiles/flags/diff?from=1&to=2", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, decode(t, rec)["flags"], 1)

	rec = a.do("GET", "/openflags/v1/audit?limit=2", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, decode(t, rec)["items"], 2)
}

func TestExtensions_SDKKeysAndCORS(t *testing.T) {
	a := newAPI(t, handlers.Options{CORSAllowedOrigins: []string{"https://shop.example.com"}})
	a.seed()
	a.do("PUT", "/openflags/v1/applications/shop/profiles/flags/flags/banner", map[string]any{"value": map[string]any{"enabled": true}})
	require.Equal(t, http.StatusCreated, a.do("POST", "/openflags/v1/applications/shop/environments/prod/profiles/flags/publish", map[string]any{}).Code)

	rec := a.do("POST", "/openflags/v1/applications/shop/sdkkeys", map[string]any{"environment": "prod", "profile": "flags"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	key := decode(t, rec)["sdkKey"].(string)

	rec = a.do("GET", "/openflags/v1/applications/shop/sdkkeys", nil)
	items := decode(t, rec)["items"].([]any)
	require.Len(t, items, 1)
	assert.NotContains(t, items[0].(map[string]any), "hash", "hashes are never returned")

	rec = a.do("GET", handlers.SDKPrefix+key, nil, "Origin", "https://shop.example.com")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "https://shop.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, true, decode(t, rec)["features"].(map[string]any)["banner"].(map[string]any)["defaultValue"])

	rec = a.do("GET", handlers.SDKPrefix+key+"?format=appconfig", nil, "Origin", "https://evil.example.com")
	assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, map[string]any{"enabled": true}, decode(t, rec)["features"].(map[string]any)["banner"].(map[string]any)["defaultValue"])

	rec = a.do("GET", handlers.GrowthBookPrefix+key, nil)
	require.Equal(t, http.StatusOK, rec.Code, "GrowthBook SDK path")
	assert.Contains(t, decode(t, rec)["features"], "banner")

	rec = a.do("OPTIONS", handlers.SDKPrefix+key, nil, "Origin", "https://shop.example.com")
	assert.Equal(t, http.StatusNoContent, rec.Code)
}
