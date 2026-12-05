package tests

import (
	"context"
	"fmt"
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
)

var cgroupID = "/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod0f1e2d3c.slice/cri-containerd-" +
	strings.Repeat("9f", 32) + ".scope"

func TestNewDimensionChipsShortensLongValuesAndLinksToTheFilter(t *testing.T) {
	chips := ui.NewDimensionChips([]model.Dimension{{Name: "id", Value: cgroupID}, {Name: "job", Value: "cadvisor"}}, "123456789012", "Prometheus", "cpu")
	require.Len(t, chips.Visible, 2)
	assert.Empty(t, chips.Hidden)

	id := chips.Visible[0]
	assert.Equal(t, cgroupID, id.Value, "the full value is kept for the title")
	assert.Len(t, []rune(id.Short), ui.DimensionValueMax)
	assert.True(t, strings.HasPrefix(id.Short, "/kubepods.slice/"), id.Short)
	assert.True(t, strings.HasSuffix(id.Short, "9f.scope"), id.Short)
	assert.Equal(t, "id="+cgroupID, id.Text())

	job := chips.Visible[1]
	assert.Equal(t, "cadvisor", job.Short)
	assert.Equal(t, "/namespaces/Prometheus?account=123456789012&q=cpu+job%3Dcadvisor", job.Href, "a click adds the chip to the current filter")
}

func TestNewDimensionChipsHidesTheRestBehindMore(t *testing.T) {
	var dims []model.Dimension
	for i := 0; i < ui.DimensionChipsVisible+3; i++ {
		dims = append(dims, model.Dimension{Name: fmt.Sprintf("k%d", i), Value: "v"})
	}
	chips := ui.NewDimensionChips(dims, "1", "NS/With Space", "")
	assert.Len(t, chips.Visible, ui.DimensionChipsVisible)
	assert.Len(t, chips.Hidden, 3)
	assert.Equal(t, "/namespaces/NS%2FWith%20Space?account=1&q=k0%3Dv", chips.Visible[0].Href)
}

// TestNamespacePageRendersDimensionChips renders a remote_write-like series
// with a ~600-character dimension list: chips instead of one long string, the
// table in its own scroll box, and filtering on several name=value terms.
func TestNamespacePageRendersDimensionChips(t *testing.T) {
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	dims := []model.Dimension{
		{Name: "cluster", Value: "super6c"}, {Name: "container", Value: "artia-api"}, {Name: "id", Value: cgroupID},
		{Name: "image", Value: "ecr-api.openaws.example.com/team/artia-api@sha256:" + strings.Repeat("ab", 32)},
		{Name: "instance", Value: "10.0.12.34:10250"}, {Name: "job", Value: "kubelet"},
		{Name: "name", Value: strings.Repeat("k8s_artia-api_", 8)}, {Name: "namespace", Value: "artia"}, {Name: "pod", Value: "artia-api-7d9c8b6f5-x2x9z"},
	}
	other := model.NewMetricID("Prometheus", "container_cpu_usage_seconds_total", []model.Dimension{{Name: "job", Value: "other"}})
	metric := model.NewMetricID("Prometheus", "container_cpu_usage_seconds_total", dims)
	_, err := engine.Put(context.Background(), "123456789012", []model.Datum{
		{Metric: metric, Timestamp: now, Agg: model.SingleValue(1, now)},
		{Metric: other, Timestamp: now, Agg: model.SingleValue(1, now)},
	})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(ui.Options{Engine: engine, Credentials: credentials.NewMemoryCredentialStore(),
		EndpointURL: "http://localhost:9340", Region: "us-east-1", AccountID: "123456789012",
		Log: logger.New("test", logger.UncontextualLoggerType, slog.LevelError)}))

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/namespaces/Prometheus?q=job%3Dkubelet+namespace%3Dartia", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `<div class="table-wrap"><table class="table">`)
	assert.Contains(t, body, `<td data-label="Dimensions" class="cell-wrap"><div class="dim-chips">`)
	assert.Contains(t, body, `title="id=`+cgroupID+` (add to the filter)"`)
	assert.NotContains(t, body, ">"+cgroupID+"<", "the long value is shortened in the chip")
	assert.Contains(t, body, `+3 more`)
	assert.NotContains(t, body, "job=other", "every filter term must match")
	assert.Equal(t, 1, strings.Count(body, `data-label="Dimensions"`), "one series matches")
}
