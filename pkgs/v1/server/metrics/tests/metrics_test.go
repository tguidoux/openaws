package metrics_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/server/metrics"
)

func TestServer_MetricsEndpoint(t *testing.T) {
	reg := prometheus.NewRegistry()
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "opentest_api_requests_total",
		Help: "Total number of test API requests by action.",
	}, []string{"action"})
	reg.MustRegister(counter)
	counter.WithLabelValues("GetWidget").Inc()

	srv := metrics.NewServerForRegistry(0, nil, promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/metrics")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	body := make([]byte, 4096)
	n, _ := resp.Body.Read(body)
	bodyStr := string(body[:n])
	assert.Contains(t, bodyStr, "opentest_api_requests_total")
	assert.Contains(t, bodyStr, "GetWidget")
}

func TestServer_GracefulShutdown(t *testing.T) {
	// Use port 0 to let the OS pick an ephemeral port, avoiding conflicts.
	srv := metrics.NewServer(0, nil)

	go func() {
		_ = srv.Start()
	}()

	// Give the server a brief moment to bind.
	time.Sleep(50 * time.Millisecond)

	// Graceful shutdown should succeed.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := srv.Stop(ctx)
	assert.NoError(t, err)
}

func TestServer_MetricsContentType(t *testing.T) {
	reg := prometheus.NewRegistry()
	srv := metrics.NewServerForRegistry(0, nil, promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/metrics")
	require.NoError(t, err)
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	assert.Contains(t, ct, "text/plain")
}
