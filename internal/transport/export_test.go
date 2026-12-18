package transport

import (
	"log/slog"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
)

// MetricsHandler exposes metricsHandler to the tests.
// logger: The logger of failed gatherings.
// gatherer: The source of the metrics.
func MetricsHandler(logger *slog.Logger, gatherer prometheus.Gatherer) http.Handler {
	return metricsHandler(logger, gatherer)
}
