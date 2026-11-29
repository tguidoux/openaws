package handlers

import (
	"github.com/prometheus/client_golang/prometheus"
)

var (
	// apiRequestsTotal counts API requests by action and outcome.
	apiRequestsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "openflags_api_requests_total",
		Help: "Total number of API requests by action and outcome.",
	}, []string{"action", "outcome"})

	// evaluationsTotal counts server-side flag evaluations.
	evaluationsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "openflags_evaluations_total",
		Help: "Total number of server-side flag evaluations by flag and result source.",
	}, []string{"flag", "source"})

	// configurationPollsTotal counts AppConfigData polls by outcome.
	configurationPollsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "openflags_configuration_polls_total",
		Help: "Total number of GetLatestConfiguration and SDK payload requests by outcome (changed, unchanged).",
	}, []string{"api", "outcome"})
)

func init() {
	prometheus.MustRegister(apiRequestsTotal, evaluationsTotal, configurationPollsTotal)
}

// observeRequest records one API request in the apiRequestsTotal counter.
func observeRequest(action, outcome string) {
	apiRequestsTotal.WithLabelValues(action, outcome).Inc()
}
