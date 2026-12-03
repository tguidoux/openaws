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

func TestPagesRender(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	metric := model.NewMetricID("Datadog", "system.load.1", []model.Dimension{{Name: "host", Value: "web-1"}})
	_, err := engine.Put(context.Background(), "123456789012", []model.Datum{{Metric: metric, Timestamp: now, Agg: model.SingleValue(0.5, now)}})
	require.NoError(t, err)
	threshold := 2.0
	_, err = engine.PutMetricAlarm("123456789012", cloudwatch.Alarm{Name: "load-high", Namespace: "Datadog", MetricName: "system.load.1",
		Statistic: "Average", Period: 60, EvaluationPeriods: 1, Threshold: &threshold, ComparisonOperator: "GreaterThanThreshold"})
	require.NoError(t, err)

	srv := openUI(ui.NewServer(ui.Options{
		Engine: engine, Credentials: credentials.NewMemoryCredentialStore(), EndpointURL: "http://localhost:9340",
		Region: "us-east-1", AccountID: "123456789012", MetricsEnabled: true, Log: log,
		Intakes: ui.Intakes{APIKeyRequired: true, Datadog: true, OTLP: true, OTLPGRPCPort: 4317, RemoteWrite: true, PromQL: true, StatsDPort: 8125},
	}))
	id := metric.Hash()
	for path, want := range map[string]string{
		"/":                   "Datadog",
		"/namespaces/Datadog": "system.load.1",
		"/alarms":             "Average(Datadog/system.load.1, 60s) &gt; 2 for 1 of 1 periods",
		"/series/" + id:       "host=web-1",
		"/intake":             "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://localhost:9340/v1/metrics",
		"/credentials":        "Credentials",
		"/metrics":            "Metrics",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/series/"+id+"/data?range=15m&stat=Maximum", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var data struct {
		Values []float64 `json:"values"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &data))
	assert.Equal(t, []float64{0.5}, data.Values)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/series/unknown", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)

	req := httptest.NewRequest(http.MethodPost, "/series/"+id+"/delete", strings.NewReader(""))
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	all, _ := engine.AllSeries("123456789012")
	assert.Empty(t, all)
}

// TestPagesWorkBehindTheConsoleProxy checks the conventions the openaws console
// proxy relies on (docs/console.md): JS requests go through uiPath() and
// links are root-relative so the proxy can rewrite them.
func TestPagesWorkBehindTheConsoleProxy(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	metric := model.NewMetricID("App", "m", nil)
	_, err := engine.Put(context.Background(), "123456789012", []model.Datum{{Metric: metric, Timestamp: now, Agg: model.SingleValue(1, now)}})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(ui.Options{Engine: engine, Credentials: credentials.NewMemoryCredentialStore(),
		EndpointURL: "http://localhost:9340", Region: "us-east-1", AccountID: "123456789012", Log: log}))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/series/"+metric.Hash(), nil))
	body := rec.Body.String()
	assert.Contains(t, body, "fetch(uiPath('/api/series/")
	assert.NotContains(t, body, "fetch('/")
	assert.Contains(t, body, `href="/namespaces/App`)
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}

// TestTerraformPage checks that the Terraform tab points the provider at this
// server and shows examples/cloudwatch/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	srv := openUI(ui.NewServer(ui.Options{
		Engine: cloudwatch.New(memory.New(), cloudwatch.Options{}), Credentials: credentials.NewMemoryCredentialStore(),
		EndpointURL: "http://localhost:9340", Region: "us-east-1", AccountID: "123456789012",
		Log: logger.New("test", logger.UncontextualLoggerType, slog.LevelError),
	}))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/terraform", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `cloudwatch = &#34;http://localhost:9340&#34;`)
	assert.Contains(t, body, `aws_cloudwatch_metric_alarm`)
}
