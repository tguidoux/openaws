package tests

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

const account = "123456789012"

func alarmEngine(t *testing.T) *cloudwatch.Engine {
	t.Helper()
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	threshold := 90.0
	_, err := engine.PutMetricAlarm(account, cloudwatch.Alarm{Name: "cpu high/web", Namespace: "AWS/EC2", MetricName: "CPUUtilization",
		Statistic: "Average", Period: 60, EvaluationPeriods: 1, Threshold: &threshold, ComparisonOperator: "GreaterThanThreshold"})
	require.NoError(t, err)
	require.NoError(t, engine.SetAlarmState(account, "cpu high/web", cloudwatch.StateAlarm, "Threshold crossed", ""))
	return engine
}

func TestAlarmPageShowsItsHistory(t *testing.T) {
	engine := alarmEngine(t)
	srv := openUI(ui.NewServer(ui.Options{Engine: engine, Credentials: credentials.NewMemoryCredentialStore(),
		Region: "us-east-1", AccountID: account, Log: logger.New("test", logger.UncontextualLoggerType, slog.LevelError)}))

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/alarms", nil))
	assert.Contains(t, rec.Body.String(), `href="/alarm?account=123456789012&amp;name=cpu&#43;high%2Fweb"`, "the list links to the detail page")

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/alarm?account=123456789012&name=cpu+high%2Fweb", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "<h2>History</h2>")
	assert.Contains(t, body, "Alarm updated from INSUFFICIENT_DATA to ALARM")
	assert.Contains(t, body, `data-tone="danger"`)
	assert.Contains(t, body, "Threshold crossed")

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/alarm?name=nope", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "Alarm not found")
}

func TestOverviewListsAlarmsInAlarm(t *testing.T) {
	ov, err := ui.Overview(alarmEngine(t), account)(context.Background())
	require.NoError(t, err)
	require.Len(t, ov.Attention, 1)
	assert.Equal(t, "cpu high/web", ov.Attention[0].Title)
	assert.Equal(t, "danger", ov.Attention[0].Tone)
	assert.Equal(t, 1, ov.Stats[1].Value, "in alarm")
	require.NotEmpty(t, ov.Recent)
	assert.Contains(t, ov.Recent[0].Title, "Alarm updated from INSUFFICIENT_DATA to ALARM")
}
