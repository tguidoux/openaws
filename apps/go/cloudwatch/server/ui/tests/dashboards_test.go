package tests

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

const dashAccount = "123456789012"

func dashboardUI(t *testing.T, auth sharedui.Auth) (*sharedui.Server, *cloudwatch.Engine) {
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	m := model.NewMetricID("App", "Latency", []model.Dimension{{Name: "host", Value: "web-1"}})
	_, err := engine.Put(context.Background(), dashAccount, []model.Datum{{Metric: m, Timestamp: now.Add(-time.Minute), Agg: model.SingleValue(42, now)}})
	require.NoError(t, err)
	srv := ui.NewServer(ui.Options{Engine: engine, Credentials: credentials.NewMemoryCredentialStore(), EndpointURL: "http://localhost:9340",
		Region: "us-east-1", AccountID: dashAccount, Log: logger.New("test", logger.UncontextualLoggerType, slog.LevelError)})
	srv.SetAuth(auth)
	return srv, engine
}

func send(srv *sharedui.Server, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "example.com"
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://example.com")
	}
	if strings.HasPrefix(body, "name=") || strings.HasPrefix(body, "series=") || strings.HasPrefix(body, "target=") {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestDashboardPagesAndEditorAPI(t *testing.T) {
	srv, engine := dashboardUI(t, sharedui.Auth{Open: true})

	rec := send(srv, http.MethodPost, "/dashboards", "name=ops")
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/dashboards/ops?account="+dashAccount+"&edit=1", rec.Header().Get("Location"))

	rec = send(srv, http.MethodGet, "/dashboards", "")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/dashboards/ops?account=`+dashAccount+`"`)
	assert.Contains(t, body, "Kubernetes")
	assert.Contains(t, body, `class="table-wrap"`)

	rec = send(srv, http.MethodGet, "/dashboards/ops", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "window.openawsRefresh")
	assert.Contains(t, rec.Body.String(), "uiPath")

	newBody := `{"widgets":[{"type":"metric","x":0,"y":0,"width":12,"height":6,"properties":{"region":"us-east-1","view":"singleValue","metrics":[["App","Latency","host","web-1"]]}}]}`
	rec = send(srv, http.MethodPut, "/api/dashboards/ops", newBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	d, err := engine.GetDashboard(dashAccount, "ops")
	require.NoError(t, err)
	assert.Equal(t, newBody, string(d.Body))

	rec = send(srv, http.MethodPut, "/api/dashboards/ops", `{"widgets":[{"type":"nope","properties":{}}]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"dataPath":"/widgets/0/type"`)

	rec = send(srv, http.MethodPut, "/api/dashboards/builtin-host", newBody)
	assert.Equal(t, http.StatusForbidden, rec.Code, "built-in dashboards are read-only")

	req := `{"widget":{"type":"metric","properties":{"region":"us-east-1","metrics":[["App","Latency","host","$h"]]}},` +
		`"variables":[{"type":"pattern","pattern":"\\$h","id":"h"}],"values":{"h":"web-1"},"start":"-PT1H"}`
	rec = send(srv, http.MethodPost, "/api/widgets/data", req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var data struct {
		Series []struct {
			Values []float64 `json:"values"`
		} `json:"series"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &data))
	require.Len(t, data.Series, 1)
	assert.Equal(t, []float64{42}, data.Series[0].Values)

	rec = send(srv, http.MethodPost, "/api/dashboards/terraform?name=ops", newBody)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `resource "aws_cloudwatch_dashboard" "ops"`)

	rec = send(srv, http.MethodPost, "/dashboards/builtin-host/clone", "target=my-host")
	require.Equal(t, http.StatusSeeOther, rec.Code)
	_, err = engine.GetDashboard(dashAccount, "my-host")
	require.NoError(t, err)

	rec = send(srv, http.MethodPost, "/dashboards-add-metric", "series="+model.NewMetricID("App", "Latency", []model.Dimension{{Name: "host", Value: "web-1"}}).Hash()+"&dashboard=ops&stat=p99")
	require.Equal(t, http.StatusSeeOther, rec.Code)
	d, _ = engine.GetDashboard(dashAccount, "ops")
	assert.Contains(t, string(d.Body), `"stat":"p99"`)
	assert.Empty(t, cloudwatch.ValidateDashboardBody(d.Body))

	rec = send(srv, http.MethodGet, "/api/catalog/dimensions?namespace=App", "")
	assert.JSONEq(t, `{"host":["web-1"]}`, rec.Body.String())
}

// Share links are served without sign-in, only for GET, only while valid.
func TestDashboardShareLinkIsPublicAndReadOnly(t *testing.T) {
	srv, engine := dashboardUI(t, sharedui.Auth{Service: "cloudwatch", Title: "OpenCloudWatch",
		Authenticate: func(context.Context, *http.Request, string, string) (sharedui.Principal, error) {
			return sharedui.Principal{}, sharedui.ErrInvalidLogin
		}})
	_, err := engine.PutDashboard(dashAccount, "ops", []byte(`{"widgets":[{"type":"metric","properties":{"region":"us-east-1","metrics":[["App","Latency","host","web-1"]]}}]}`), "")
	require.NoError(t, err)
	sh, token, err := engine.CreateDashboardShare(dashAccount, "ops", "alice", time.Time{}, "", "")
	require.NoError(t, err)

	rec := send(srv, http.MethodGet, "/dashboards/ops", "")
	assert.Equal(t, http.StatusSeeOther, rec.Code, "the private page requires a sign-in")

	rec = send(srv, http.MethodGet, "/shared/"+token, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Read-only")
	assert.NotContains(t, rec.Body.String(), `data-cwd-action="save"`)

	rec = send(srv, http.MethodGet, "/shared/"+token+"/widgets/0?start=-PT1H", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"values":[42]`)

	rec = send(srv, http.MethodPost, "/shared/"+token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	rec = send(srv, http.MethodGet, "/shared/"+token+"/widgets/7", "")
	assert.Equal(t, http.StatusNotFound, rec.Code)

	require.NoError(t, engine.RevokeDashboardShare(dashAccount, "ops", sh.ID))
	rec = send(srv, http.MethodGet, "/shared/"+token, "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
