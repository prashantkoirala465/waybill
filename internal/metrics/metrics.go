// Package metrics defines every Prometheus series this project exposes, in
// one place, so cardinality stays deliberate. None of these carry a
// tenant_id or endpoint_id label — a metric label creates a new time series
// per distinct value forever, and this project's tenant/endpoint counts are
// unbounded and caller-controlled. That data belongs in structured logs and
// trace attributes, which don't have that cost; per-endpoint/per-tenant
// aggregates belong in Postgres queries against delivery_attempts, not in
// Prometheus.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "waybill_http_requests_total",
		Help: "Total HTTP requests handled by the API server.",
	}, []string{"method", "route", "status"})

	HTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "waybill_http_request_duration_seconds",
		Help:    "HTTP request duration in seconds, by route.",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "route"})

	EventsIngestedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "waybill_events_ingested_total",
		Help: "Total events ingested (excludes idempotent-duplicate hits, which create no new deliveries).",
	})

	DeliveriesCreatedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "waybill_deliveries_created_total",
		Help: "Total delivery rows created via event fan-out.",
	})

	IngestRateLimitRejectionsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "waybill_ingest_rate_limit_rejections_total",
		Help: "Total POST /v1/events requests rejected by the per-tenant ingestion rate limiter.",
	})

	// DeliveryAttemptsTotal's "outcome" label is a fixed, small set
	// (success/failure/dead_lettered) — not the unbounded-cardinality kind
	// this package's doc comment warns about.
	DeliveryAttemptsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "waybill_delivery_attempts_total",
		Help: "Total delivery attempts by outcome.",
	}, []string{"outcome"})

	DeliveryDispatchDuration = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "waybill_delivery_dispatch_duration_seconds",
		Help:    "Duration of real outbound HTTP dispatch attempts. Excludes attempts skipped by the circuit breaker or rate limiter — those never made a request.",
		Buckets: prometheus.DefBuckets,
	})

	CircuitBreakerSkipsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "waybill_circuit_breaker_skips_total",
		Help: "Total delivery attempts skipped because the target endpoint's circuit was open.",
	})

	EndpointRateLimitSkipsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "waybill_endpoint_rate_limit_skips_total",
		Help: "Total delivery attempts deferred by the per-endpoint dispatch rate limiter.",
	})

	PendingDeliveriesGauge = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "waybill_pending_deliveries",
		Help: "Current count of deliveries in pending status, sampled periodically by the worker.",
	})
)
