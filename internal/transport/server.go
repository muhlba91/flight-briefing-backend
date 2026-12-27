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
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// WriteTimeout is the maximum duration before timing out writes of an HTTP response.
const WriteTimeout = 60 * time.Second

// ShutdownTimeout is the maximum duration allowed for in-flight HTTP requests to drain on shutdown.
const ShutdownTimeout = 65 * time.Second

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	idleTimeout       = 2 * time.Minute
	bodyLimit         = 1 << 20 // bytes
	importBodyLimit   = 2 << 20 // bytes; accommodates a 1 MiB YAML document inside JSON
	routeBodyLimit    = 5 << 20 // bytes; accommodates a .flightplan and a .gpx file of 2 MiB each
)

// StatusFunc returns the reference seed manifest status reported on internal /status.
type StatusFunc func(ctx context.Context) (api.SystemStatusResponse, error)

// Option configures optional dependencies of Servers built by New.
type Option func(*options)

type options struct {
	authService    *auth.Service
	registry       *prometheus.Registry
	statusFunc     StatusFunc
	trustedProxies []*net.IPNet
}

// Servers holds the handlers of the public API and of the internal port.
type Servers struct {
	// API serves the API contract.
	API *echo.Echo
	// Internal serves health, status and metrics and must not be exposed publicly.
	Internal *echo.Echo

	logger *slog.Logger
}

// WithAuth wires OIDC login routes, default-deny session validation, CSRF protection and /api/auth rate limiting.
// service: The authentication service.
func WithAuth(service *auth.Service) Option {
	return func(o *options) {
		o.authService = service
	}
}

// WithRegistry configures the Prometheus registry used by HTTP metrics and served on /metrics.
// registry: The Prometheus registry to register transport metrics with.
func WithRegistry(registry *prometheus.Registry) Option {
	return func(o *options) {
		o.registry = registry
	}
}

// WithStatusFunc configures the handler behind the internal /status endpoint on port 9090.
// fn: The callback returning the seed source manifest status.
func WithStatusFunc(fn StatusFunc) Option {
	return func(o *options) {
		o.statusFunc = fn
	}
}

// WithTrustedProxies replaces the trusted proxies, by default loopback, whose X-Forwarded-For names the client.
// networks: The networks of the proxies, where none keeps the default.
func WithTrustedProxies(networks []*net.IPNet) Option {
	return func(o *options) {
		o.trustedProxies = networks
	}
}

// New builds both handlers.
// logger: The logger of requests and server events.
// handler: The implementation of the API contract.
// opts: Optional transport configuration such as auth, shared metrics registry and status checker.
func New(logger *slog.Logger, handler api.StrictServerInterface, opts ...Option) *Servers {
	cfg := options{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	registry := cfg.registry
	if registry == nil {
		registry = prometheus.NewRegistry()
	}

	public := newEcho(logger)
	public.IPExtractor = clientIPExtractor(cfg.trustedProxies)
	public.Use(
		requestID(),
		newMetrics(registry).middleware(),
		requestLogger(logger, false),
		middleware.Recover(),
		securityHeaders(),
		noStoreMiddleware(),
		limitRequestBody(),
	)

	serverInterface := api.NewStrictHandler(handler, nil)
	if cfg.authService != nil {
		public.Use(
			authRateLimitMiddleware(cfg.authService),
			defaultDenyAuthMiddleware(cfg.authService),
		)
		serverInterface = authServerWrapper{
			ServerInterface: serverInterface,
			authService:     cfg.authService,
		}
	}
	public.Use(requireJSONContentType(), rejectNULBytes())
	api.RegisterHandlers(public, serverInterface)

	internal := newEcho(logger)
	internal.Use(requestLogger(logger, true), middleware.Recover())
	internal.GET("/healthz", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, api.Health{Status: api.Ok})
	})
	internal.GET("/status", statusHandler(logger, cfg.statusFunc))
	internal.GET("/metrics", echo.WrapHandler(metricsHandler(logger, registry)))

	return &Servers{API: public, Internal: internal, logger: logger}
}

func statusHandler(logger *slog.Logger, fn StatusFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if fn == nil {
			status, _ := api.SeedStatus(c.Request().Context(), nil, time.Now().UTC())
			return c.JSON(http.StatusOK, status)
		}
		status, err := fn(c.Request().Context())
		if err != nil {
			logger.ErrorContext(c.Request().Context(), "status check failed", slog.Any(logging.KeyError, err))
			return c.JSON(http.StatusServiceUnavailable, api.Error{
				Message: http.StatusText(http.StatusServiceUnavailable),
			})
		}
		return c.JSON(http.StatusOK, status)
	}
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
		GracefulTimeout: ShutdownTimeout,
		OnShutdownError: func(err error) { shutdownErr = fmt.Errorf("failed to shut down: %w", err) },
		BeforeServeFunc: func(server *http.Server) error {
			server.ReadHeaderTimeout = readHeaderTimeout
			server.ReadTimeout = readTimeout
			//nolint:godox // reminder for future SSE endpoints (ADR 2)
			// TODO: clear WriteTimeout per request via http.ResponseController when SSE endpoints are added.
			server.WriteTimeout = WriteTimeout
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

func securityHeaders() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			h := c.Response().Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			return next(c)
		}
	}
}

func newEcho(logger *slog.Logger) *echo.Echo {
	return echo.NewWithConfig(echo.Config{
		Logger:           logger,
		HTTPErrorHandler: errorHandler(logger),
		JSONSerializer:   strictJSONSerializer{},
		Binder:           jsonBinder{},
	})
}

// clientIPExtractor reads X-Forwarded-For from the given proxies only, or from loopback without any.
func clientIPExtractor(proxies []*net.IPNet) echo.IPExtractor {
	trust := []echo.TrustOption{
		echo.TrustLoopback(len(proxies) == 0),
		echo.TrustLinkLocal(false),
		echo.TrustPrivateNet(false),
	}
	for _, network := range proxies {
		trust = append(trust, echo.TrustIPRange(network))
	}
	return echo.ExtractIPFromXFFHeader(trust...)
}
