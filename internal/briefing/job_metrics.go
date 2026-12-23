package briefing

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// JobMetrics holds Prometheus instrumentation of the briefing job queue and its runs.
type JobMetrics struct {
	queueDepth         prometheus.Gauge
	oldestQueuedAge    prometheus.Gauge
	runDuration        *prometheus.HistogramVec
	outcomesTotal      *prometheus.CounterVec
	leaseReclaimsTotal prometheus.Counter
	attemptsTotal      *prometheus.CounterVec
}

// NewJobMetrics creates and optionally registers briefing job Prometheus metrics.
// registerer: Optional Prometheus registerer; when nil, metrics are collected locally without registration.
func NewJobMetrics(registerer prometheus.Registerer) *JobMetrics {
	m := &JobMetrics{
		queueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "briefing_job_queue_depth",
			Help: "Number of queued briefing jobs.",
		}),
		oldestQueuedAge: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "briefing_job_oldest_queued_age_seconds",
			Help: "Time in seconds since the oldest queued briefing job was enqueued, 0 without one.",
		}),
		runDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "briefing_job_run_duration_seconds",
			Help:    "Duration in seconds of briefing job runs by outcome.",
			Buckets: []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 40, 50, 60},
		}, []string{"outcome"}),
		outcomesTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "briefing_job_outcomes_total",
			Help: "Number of briefing job runs and state changes by outcome and failure class.",
		}, []string{"outcome", "failure_class"}),
		leaseReclaimsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "briefing_job_lease_reclaims_total",
			Help: "Number of running briefing jobs taken back after their lease expired.",
		}),
		attemptsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "briefing_job_attempts_total",
			Help: "Number of claimed briefing jobs by attempt number.",
		}, []string{"attempt"}),
	}
	if registerer != nil {
		registerer.MustRegister(
			m.queueDepth,
			m.oldestQueuedAge,
			m.runDuration,
			m.outcomesTotal,
			m.leaseReclaimsTotal,
			m.attemptsTotal,
		)
	}
	return m
}

func (m *JobMetrics) recordQueue(depth int64, oldestAgeSeconds float64) {
	if m != nil {
		m.queueDepth.Set(float64(depth))
		m.oldestQueuedAge.Set(oldestAgeSeconds)
	}
}

func (m *JobMetrics) recordRunDuration(outcome string, duration time.Duration) {
	if m != nil {
		m.runDuration.WithLabelValues(outcome).Observe(duration.Seconds())
	}
}

func (m *JobMetrics) recordOutcome(outcome, failureClass string) {
	if m != nil {
		m.outcomesTotal.WithLabelValues(outcome, failureClass).Inc()
	}
}

func (m *JobMetrics) recordReclaim() {
	if m != nil {
		m.leaseReclaimsTotal.Inc()
	}
}

func (m *JobMetrics) recordAttempt(attempt int32) {
	if m != nil {
		m.attemptsTotal.WithLabelValues(strconv.Itoa(int(attempt))).Inc()
	}
}
