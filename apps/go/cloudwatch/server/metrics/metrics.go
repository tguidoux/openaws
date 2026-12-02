// Package metrics holds the OpenCloudWatch Prometheus collectors (prefix
// "opencloudwatch_"), registered on the default registry and served by the
// shared metrics server.
package metrics

import "github.com/prometheus/client_golang/prometheus"

var (
	// APIRequests counts CloudWatch API requests by action, protocol and outcome.
	APIRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "opencloudwatch_api_requests_total",
		Help: "Total number of CloudWatch API requests by action, protocol and outcome.",
	}, []string{"action", "protocol", "outcome"})

	// IntakeRequests counts intake requests by intake and outcome.
	IntakeRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "opencloudwatch_intake_requests_total",
		Help: "Total number of intake requests by intake (datadog, otlp_http, otlp_grpc, remote_write, statsd) and outcome.",
	}, []string{"intake", "outcome"})

	// IngestedPoints counts stored data points by intake.
	IngestedPoints = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "opencloudwatch_ingested_points_total",
		Help: "Total number of data points stored, by intake.",
	}, []string{"intake"})

	// DroppedPoints counts data points that were not stored, by intake and reason.
	DroppedPoints = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "opencloudwatch_dropped_points_total",
		Help: "Total number of data points not stored, by intake and reason (out_of_range, invalid).",
	}, []string{"intake", "reason"})

	// PromQueries counts Prometheus query API requests by endpoint and outcome.
	PromQueries = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "opencloudwatch_prometheus_api_requests_total",
		Help: "Total number of Prometheus query API requests by endpoint and outcome.",
	}, []string{"endpoint", "outcome"})

	// Series is the number of stored series (updated by the compaction loop).
	Series = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "opencloudwatch_series",
		Help: "Number of stored metric series across all accounts.",
	})

	// CompactedChunks counts chunks removed by retention.
	CompactedChunks = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "opencloudwatch_compacted_chunks_total",
		Help: "Total number of storage chunks removed by retention.",
	})

	// AlarmEvaluations counts alarm evaluations.
	AlarmEvaluations = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "opencloudwatch_alarm_evaluations_total",
		Help: "Total number of metric alarm evaluations.",
	})

	// AlarmTransitions counts alarm state changes made by the evaluator.
	AlarmTransitions = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "opencloudwatch_alarm_transitions_total",
		Help: "Total number of metric alarm state transitions made by the evaluator.",
	})
)

func init() {
	prometheus.MustRegister(APIRequests, IntakeRequests, IngestedPoints, DroppedPoints, PromQueries, Series, CompactedChunks,
		AlarmEvaluations, AlarmTransitions)
}
