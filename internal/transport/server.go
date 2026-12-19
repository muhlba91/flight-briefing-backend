package transport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

const (
	readHeaderTimeout = 5 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 2 * time.Minute
	shutdownTimeout   = 10 * time.Second
	bodyLimit         = 1 << 20 // bytes
)

// Servers holds the handlers of the public API and of the internal port.
type Servers struct {
	// API serves the API contract.
	API *echo.Echo
	// Internal serves health and metrics and must not be exposed publicly.
	Internal *echo.Echo

	logger *slog.Logger
}

// New builds both handlers.
// logger: The logger of requests and server events.
// handler: The implementation of the API contract.
func New(logger *slog.Logger, handler api.StrictServerInterface) *Servers {
	registry := prometheus.NewRegistry()

	public := newEcho(logger)
	public.Use(
		requestID(),
		newMetrics(registry).middleware(),
		requestLogger(logger, false),
		middleware.Recover(),
		middleware.BodyLimit(bodyLimit),
	)
	api.RegisterHandlers(public, api.NewStrictHandler(handler, nil))

	internal := newEcho(logger)
	internal.Use(requestLogger(logger, true), middleware.Recover())
	internal.GET("/healthz", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, api.Health{Status: api.Ok})
	})
	internal.GET("/metrics", echo.WrapHandler(metricsHandler(logger, registry)))

	return &Servers{API: public, Internal: internal, logger: logger}
}

// Serve serves both listeners until the context is canceled or one of them fails, then shuts both down.
// ctx: The context whose cancellation starts the graceful shutdown.
// apiListener: The listener of the public API.
// internalListener: The listener of health and metrics.
func (s *Servers) Serve(ctx context.Context, apiListener net.Listener, internalListener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var group sync.WaitGroup
	var apiErr, internalErr error
	group.Go(func() {
		defer cancel()
		apiErr = s.serve(ctx, s.API, apiListener)
	})
	group.Go(func() {
		defer cancel()
		internalErr = s.serve(ctx, s.Internal, internalListener)
	})
	group.Wait()

	return errors.Join(apiErr, internalErr)
}

func (s *Servers) serve(ctx context.Context, handler http.Handler, listener net.Listener) error {
	var shutdownErr error
	config := echo.StartConfig{
		Listener:        listener,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: shutdownTimeout,
		OnShutdownError: func(err error) { shutdownErr = fmt.Errorf("failed to shut down: %w", err) },
		BeforeServeFunc: func(server *http.Server) error {
			server.ReadHeaderTimeout = readHeaderTimeout
			//nolint:godox // reminder for future SSE endpoints (ADR 2)
			// TODO: clear WriteTimeout per request via http.ResponseController when SSE endpoints are added.
			server.WriteTimeout = writeTimeout
			server.IdleTimeout = idleTimeout
			return nil
		},
	}
	s.logger.InfoContext(ctx, "server started", slog.String(logging.KeyAddress, listener.Addr().String()))

	if err := config.Start(ctx, handler); err != nil {
		return fmt.Errorf("failed to serve on %q: %w", listener.Addr().String(), err)
	}
	return shutdownErr
}

func newEcho(logger *slog.Logger) *echo.Echo {
	return echo.NewWithConfig(echo.Config{
		Logger:           logger,
		HTTPErrorHandler: errorHandler(logger),
	})
}
