package auth

import "github.com/prometheus/client_golang/prometheus"

// Metrics holds Prometheus counters for authentication, session, CSRF and rate-limit outcomes.
type Metrics struct {
	oidcEvents          *prometheus.CounterVec
	sessionRejections   *prometheus.CounterVec
	csrfRejections      prometheus.Counter
	rateLimitRejections prometheus.Counter
}

// NewMetrics creates and optionally registers the authentication Prometheus metrics.
// registerer: Optional Prometheus registerer; when nil, metrics are collected locally without registration.
func NewMetrics(registerer prometheus.Registerer) *Metrics {
	m := &Metrics{
		oidcEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auth_oidc_events_total",
			Help: "Number of OIDC authentication flow events by outcome.",
		}, []string{"event"}),
		sessionRejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auth_session_rejections_total",
			Help: "Number of rejected session authentication checks by reason.",
		}, []string{"reason"}),
		csrfRejections: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auth_csrf_rejections_total",
			Help: "Number of mutating API requests rejected due to missing or invalid CSRF tokens.",
		}),
		rateLimitRejections: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auth_rate_limit_rejections_total",
			Help: "Number of /api/auth requests rejected by the per-IP rate limiter.",
		}),
	}
	if registerer != nil {
		registerer.MustRegister(
			m.oidcEvents,
			m.sessionRejections,
			m.csrfRejections,
			m.rateLimitRejections,
		)
	}
	return m
}

func (m *Metrics) recordOIDCEvent(event string) {
	if m != nil {
		m.oidcEvents.WithLabelValues(event).Inc()
	}
}

func (m *Metrics) recordSessionRejection(reason string) {
	if m != nil {
		m.sessionRejections.WithLabelValues(reason).Inc()
	}
}

func (m *Metrics) recordCSRFRejection() {
	if m != nil {
		m.csrfRejections.Inc()
	}
}

func (m *Metrics) recordRateLimitRejection() {
	if m != nil {
		m.rateLimitRejections.Inc()
	}
}
