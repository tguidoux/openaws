package ui

import (
	"net/http"
	"sort"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// MetricRow is one sample of a metric family, with its labels rendered as
// "key=value, key2=value2" for display.
type MetricRow struct {
	Labels string
	Value  float64
}

// MetricFamily is one Prometheus metric family formatted for the shared
// metrics page.
type MetricFamily struct {
	Name string
	Help string
	Rows []MetricRow
}

// MetricPage is the data for the shared metrics template.
type MetricPage struct {
	*Page
	Families []MetricFamily
}

// CollectMetricFamilies summarizes the gathered metric families whose name
// starts with prefix from the given gatherer (typically
// prometheus.DefaultGatherer and the service's metric prefix such as
// "openssm_" or "opensqs_"). Families are sorted by name and rows by labels.
func CollectMetricFamilies(gatherer prometheus.Gatherer, prefix string) []MetricFamily {
	mfs, err := gatherer.Gather()
	if err != nil {
		return nil
	}
	var out []MetricFamily
	for _, mf := range mfs {
		if !strings.HasPrefix(mf.GetName(), prefix) {
			continue
		}
		f := MetricFamily{Name: mf.GetName(), Help: mf.GetHelp()}
		for _, m := range mf.GetMetric() {
			f.Rows = append(f.Rows, MetricRow{Labels: labelString(m), Value: metricValue(m)})
		}
		sort.Slice(f.Rows, func(i, j int) bool { return f.Rows[i].Labels < f.Rows[j].Labels })
		out = append(out, f)
	}
	return out
}

// MetricsTemplate returns the shared metrics page template source. The page
// expects data of type *ui.MetricPage (or any value exposing .Families and
// the shared page fields) and renders one card per metric family.
func MetricsTemplate() string {
	return mustRead(assetsFS, "templates/metrics.html")
}

func labelString(m *dto.Metric) string {
	parts := make([]string, 0, len(m.GetLabel()))
	for _, lp := range m.GetLabel() {
		parts = append(parts, lp.GetName()+"="+lp.GetValue())
	}
	return strings.Join(parts, ", ")
}

func metricValue(m *dto.Metric) float64 {
	switch {
	case m.GetCounter() != nil:
		return m.GetCounter().GetValue()
	case m.GetGauge() != nil:
		return m.GetGauge().GetValue()
	case m.GetHistogram() != nil:
		return float64(m.GetHistogram().GetSampleCount())
	}
	return 0
}

// MetricRoutes registers the shared metrics page and its JSON API on mux.
// The page is only served when metricsEnabled; gatherer is typically
// prometheus.DefaultGatherer and prefix the service's metric name prefix
// (e.g. "openssm_"). render is provided by the service.
//
//	GET /metrics      — metrics dashboard page
//	GET /api/metrics  — JSON API for auto-refresh
func MetricRoutes(mux *http.ServeMux, metricsEnabled bool, gatherer prometheus.Gatherer, prefix string, render func(http.ResponseWriter, *MetricPage)) {
	if !metricsEnabled {
		notFound := func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
		mux.HandleFunc("GET /metrics", notFound)
		mux.HandleFunc("GET /api/metrics", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"metrics not enabled"}`, http.StatusNotFound)
		})
		return
	}
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		p := &Page{Title: "Metrics", Nav: "metrics", MetricsEnabled: true}
		render(w, &MetricPage{
			Page:     p,
			Families: CollectMetricFamilies(gatherer, prefix),
		})
	})
	mux.HandleFunc("GET /api/metrics", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, CollectMetricFamilies(gatherer, prefix))
	})
}
