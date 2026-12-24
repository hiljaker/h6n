// Package metrics defines the Prometheus metrics exposed by h6n.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// Metrics bundles the process metrics.
type Metrics struct {
	Registry           *prometheus.Registry
	HTTPRequests       *prometheus.CounterVec
	HTTPDuration       *prometheus.HistogramVec
	IncidentsTriggered prometheus.Counter
	Deliveries         *prometheus.CounterVec
	Escalations        prometheus.Counter
}

// New registers all h6n metrics on a fresh registry.
func New() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "h6n_http_requests_total", Help: "HTTP requests by route and status.",
		}, []string{"method", "route", "status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "h6n_http_request_duration_seconds", Help: "HTTP request duration in seconds.", Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		IncidentsTriggered: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "h6n_incidents_triggered_total", Help: "Incidents created from ingest events.",
		}),
		Deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "h6n_notification_deliveries_total", Help: "Notification delivery outcomes.",
		}, []string{"channel_type", "result"}),
		Escalations: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "h6n_escalation_steps_total", Help: "Escalation steps processed.",
		}),
	}
	reg.MustRegister(m.HTTPRequests, m.HTTPDuration, m.IncidentsTriggered, m.Deliveries, m.Escalations,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}
