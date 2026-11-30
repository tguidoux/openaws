package handlers

import (
	"github.com/prometheus/client_golang/prometheus"
)

// apiRequestsTotal counts API requests by action and outcome.
var apiRequestsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "opencodedeploy_api_requests_total",
	Help: "Total number of API requests by action and outcome.",
}, []string{"action", "outcome"})

func init() {
	prometheus.MustRegister(apiRequestsTotal)
}

// observeRequest records one API request in the apiRequestsTotal counter.
func observeRequest(action, outcome string) {
	apiRequestsTotal.WithLabelValues(action, outcome).Inc()
}
