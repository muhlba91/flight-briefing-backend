package weather

import "github.com/prometheus/client_golang/prometheus"

// Metrics holds Prometheus instrumentation for NOAA AWC HTTP requests, cache behavior, and parser token gaps.
type Metrics struct {
	awcRequestsTotal         *prometheus.CounterVec
	awcRequestDuration       *prometheus.HistogramVec
	awcCacheEventsTotal      *prometheus.CounterVec
	awcSemaphoreWaitDuration prometheus.Histogram
	awcRateLimitWaitDuration prometheus.Histogram
	awcPausesTotal           prometheus.Counter
	parseUnknownTokensTotal  *prometheus.CounterVec
}

// NewMetrics creates and optionally registers weather Prometheus metrics.
// registerer: Optional Prometheus registerer; when nil, metrics are collected locally without registration.
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	m := &Metrics{
		awcRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "weather_awc_requests_total",
			Help: "Number of outbound NOAA AWC weather requests by report kind and outcome.",
		}, []string{metricLabelKind, "outcome"}),
		awcRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "weather_awc_request_duration_seconds",
			Help: "Duration in seconds of outbound NOAA AWC weather requests by report kind and outcome.",
		}, []string{metricLabelKind, "outcome"}),
		awcCacheEventsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "weather_awc_cache_events_total",
			Help: "Number of weather cache lookups by report kind and event (hit, miss, cooldown).",
		}, []string{metricLabelKind, "event"}),
		awcSemaphoreWaitDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "weather_awc_semaphore_wait_seconds",
			Help:    "Time in seconds spent waiting for a NOAA AWC concurrency slot, also while the slots wait for the rate limit; a pause ends the wait.",
			Buckets: waitBuckets(),
		}),
		awcRateLimitWaitDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "weather_awc_rate_limit_wait_seconds",
			Help:    "Time in seconds a request with a concurrency slot spent waiting for the NOAA AWC rate limit, also behind other requests; a pause ends the wait.",
			Buckets: waitBuckets(),
		}),
		awcPausesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "weather_awc_pauses_total",
			Help: "Number of pauses of all NOAA AWC requests after a status 429; a running pause counts again each time its end has moved by at least 1 s.",
		}),
		parseUnknownTokensTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "weather_parse_unknown_tokens_total",
			Help: "Number of unrecognized weather report tokens encountered by report kind.",
		}, []string{"report_kind"}),
	}
	if registerer != nil {
		registerer.MustRegister(
			m.awcRequestsTotal,
			m.awcRequestDuration,
			m.awcCacheEventsTotal,
			m.awcSemaphoreWaitDuration,
			m.awcRateLimitWaitDuration,
			m.awcPausesTotal,
			m.parseUnknownTokensTotal,
		)
	}
	return m
}

// waitBuckets are the histogram buckets of the waits before a request, up to the fetch deadline.
func waitBuckets() []float64 {
	return []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 40}
}

// RecordUnknownTokens increments the unrecognized token counter for a parsed report.
// reportKind: The report kind label (METAR, SPECI, or TAF).
// count: Number of unrecognized tokens encountered.
func (m *Metrics) RecordUnknownTokens(reportKind string, count int) {
	if m != nil && count > 0 {
		m.parseUnknownTokensTotal.WithLabelValues(reportKind).Add(float64(count))
	}
}

func (m *Metrics) recordRequest(kind, outcome string, durationSeconds float64) {
	if m != nil {
		m.awcRequestsTotal.WithLabelValues(kind, outcome).Inc()
		m.awcRequestDuration.WithLabelValues(kind, outcome).Observe(durationSeconds)
	}
}

func (m *Metrics) recordCacheEvent(kind, event string) {
	if m != nil {
		m.awcCacheEventsTotal.WithLabelValues(kind, event).Inc()
	}
}

func (m *Metrics) recordSemaphoreWait(durationSeconds float64) {
	if m != nil {
		m.awcSemaphoreWaitDuration.Observe(max(durationSeconds, 0))
	}
}

func (m *Metrics) recordPause() {
	if m != nil {
		m.awcPausesTotal.Inc()
	}
}

func (m *Metrics) recordRateLimitWait(durationSeconds float64) {
	if m != nil {
		m.awcRateLimitWaitDuration.Observe(max(durationSeconds, 0))
	}
}
