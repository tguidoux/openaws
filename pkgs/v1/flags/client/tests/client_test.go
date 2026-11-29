package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags/client"
)

const payload = `{"status":200,"version":3,"format":"appconfig","features":{
  "checkout":{"defaultValue":{"enabled":false},"rules":[
    {"id":"beta","condition":{"plan":"beta"},"force":{"enabled":true,"color":"blue"}},
    {"id":"exp","key":"checkout-exp","hashVersion":2,"variations":[{"enabled":true,"color":"red"},{"enabled":true,"color":"green"}],"weights":[0.5,0.5],"meta":[{"key":"red"},{"key":"green"}]}
  ]},
  "banner":{"defaultValue":{"enabled":true,"limit":3}}
}}`

func newServer(t *testing.T, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/openflags/v1/sdk/sdk-test" {
			http.Error(w, `{"Message":"Invalid SDK key"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("ETag", `"v3"`)
		if r.Header.Get("If-None-Match") == `"v3"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClient_EvaluatesLocally(t *testing.T) {
	var requests atomic.Int32
	srv := newServer(t, &requests)
	var exposures []string
	c, err := client.New(context.Background(), client.Options{
		Endpoint: srv.URL, SDKKey: "sdk-test", RefreshInterval: -1,
		OnExperimentViewed: func(exp, variation string, _ client.Attributes) { exposures = append(exposures, exp+":"+variation) },
	})
	require.NoError(t, err)
	defer c.Close()

	assert.Equal(t, 3, c.Version())
	assert.True(t, c.IsOn("banner", nil))
	assert.Equal(t, 3.0, c.Number("banner", "limit", nil, 0))

	beta := client.Attributes{"id": "u1", "plan": "beta"}
	assert.Equal(t, "blue", c.String("checkout", "color", beta, "none"))
	assert.Equal(t, "beta", c.Evaluate("checkout", beta).RuleID)

	r := c.Evaluate("checkout", client.Attributes{"id": "u1"})
	assert.True(t, r.Enabled)
	assert.Contains(t, []string{"red", "green"}, r.VariationKey)
	assert.Equal(t, r.VariationKey, c.Evaluate("checkout", client.Attributes{"id": "u1"}).VariationKey, "sticky")
	assert.NotEmpty(t, exposures)

	assert.False(t, c.IsOn("unknown", nil))
	assert.Equal(t, "x", c.String("unknown", "color", nil, "x"))
	assert.Equal(t, int32(1), requests.Load(), "evaluations never hit the network")
}

func TestClient_RefreshUsesETag(t *testing.T) {
	var requests atomic.Int32
	srv := newServer(t, &requests)
	c, err := client.New(context.Background(), client.Options{Endpoint: srv.URL, SDKKey: "sdk-test", RefreshInterval: -1})
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.Refresh(context.Background()))
	assert.True(t, c.IsOn("banner", nil), "flags are kept on 304")
	assert.Equal(t, int32(2), requests.Load())
}

func TestClient_InvalidKey(t *testing.T) {
	var requests atomic.Int32
	srv := newServer(t, &requests)
	_, err := client.New(context.Background(), client.Options{Endpoint: srv.URL, SDKKey: "nope", RefreshInterval: -1})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
	_, err = client.New(context.Background(), client.Options{})
	assert.Error(t, err)
}
