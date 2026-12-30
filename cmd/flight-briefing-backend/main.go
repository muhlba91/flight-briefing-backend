package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/configuration"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// Version and Gitsha of the current build.
//
//nolint:gochecknoglobals // set at build time using ldflags
var (
	Version = "local"
	Gitsha  = "unknown"
)

// The pool needs two connections per job worker (run and lease renewal), one for the sweeper and five for requests
// and the readiness probe.
const (
	connsPerWorker     = 2
	connsBesideWorkers = 6
)

var errUnknownCommand = errors.New("unknown command")

// main is the entry point of the application.
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// the first signal restores the default handling, so that a second one ends the process
	context.AfterFunc(ctx, stop)
	logOutput, err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()

	if err != nil {
		logging.New(logOutput).Error("failed to run", slog.Any(logging.KeyError, err))
		os.Exit(1)
	}
}

// run executes the command and returns the writer of the log lines, which is stderr where stdout carries the
// result of the command.
func run(ctx context.Context, args []string, stdout io.Writer, stderr io.Writer) (io.Writer, error) {
	cli, err := configuration.Parse(args)
	if err != nil {
		logOutput := stdout
		if namesSeedCheck(args) {
			logOutput = stderr
		}
		return logOutput, fmt.Errorf("failed to parse configuration: %w", err)
	}
	logOutput := stdout
	if cli.Command == configuration.CommandSeed && cli.Seed.Check {
		logOutput = stderr
	}
	logger := logging.NewWithLevel(logOutput, cli.LogLevel)

	switch cli.Command {
	case configuration.CommandMigrate:
		return logOutput, runMigrate(ctx, logger, cli.Migrate)
	case configuration.CommandSeed:
		if cli.Seed.Check {
			return logOutput, runSeedCheck(ctx, logger, cli.Seed, stdout)
		}
		return logOutput, runSeed(ctx, logger, cli.Seed)
	case configuration.CommandServe:
		return logOutput, runServe(ctx, logger, cli.Serve)
	default:
		return logOutput, fmt.Errorf("%w: %q", errUnknownCommand, cli.Command)
	}
}

// namesSeedCheck reports whether the arguments ask for a seed check, for a failed parse which names no command.
func namesSeedCheck(args []string) bool {
	return slices.Contains(args, "seed") && slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--check" || strings.HasPrefix(arg, "--check=")
	})
}

func runMigrate(ctx context.Context, logger *slog.Logger, cfg configuration.MigrateConfig) error {
	logger.InfoContext(ctx, "applying migrations",
		slog.String(logging.KeyVersion, Version), slog.String(logging.KeyGitsha, Gitsha))
	if err := db.Migrate(ctx, cfg.DatabaseOwnerURL, logger); err != nil {
		return fmt.Errorf("failed to run migrations: %w", err)
	}
	logger.InfoContext(ctx, "migrations complete")
	return nil
}

func runSeed(ctx context.Context, logger *slog.Logger, cfg configuration.SeedConfig) error {
	logger.InfoContext(ctx, "loading reference seed",
		slog.String(logging.KeyVersion, Version), slog.String(logging.KeyGitsha, Gitsha))
	summary, err := db.LoadSeedFile(ctx, cfg.DatabaseOwnerURL, cfg.File, db.SeedOptions{
		AllowOlder: cfg.AllowOlder,
	})
	if err != nil {
		return fmt.Errorf("failed to load reference seed: %w", err)
	}
	logger.InfoContext(ctx, "reference seed loaded",
		slog.String(logging.KeyEdition, summary.Edition),
		slog.String(logging.KeyValidFrom, summary.ValidFrom),
		slog.String(logging.KeyValidTo, summary.ValidTo),
		slog.Int(logging.KeyAerodromes, summary.Aerodromes),
		slog.Int(logging.KeyRunways, summary.Runways),
		slog.Int(logging.KeyStations, summary.Stations),
		slog.Int(logging.KeyDefaultPins, summary.DefaultPins),
	)
	return nil
}

func runSeedCheck(
	ctx context.Context,
	logger *slog.Logger,
	cfg configuration.SeedConfig,
	output io.Writer,
) error {
	logger.InfoContext(ctx, "checking reference seed",
		slog.String(logging.KeyVersion, Version), slog.String(logging.KeyGitsha, Gitsha))
	check, err := db.CheckSeedFile(ctx, cfg.DatabaseOwnerURL, cfg.File, db.SeedOptions{
		AllowOlder: cfg.AllowOlder,
	})
	if err != nil {
		return fmt.Errorf("failed to check reference seed: %w", err)
	}
	if _, err = io.WriteString(output, check.String()); err != nil {
		return fmt.Errorf("failed to write the reference seed check: %w", err)
	}
	return nil
}

func runServe(ctx context.Context, logger *slog.Logger, cfg configuration.Config) error {
	loadedRules, err := rules.Load()
	if err != nil {
		return fmt.Errorf("failed to load embedded briefing rules: %w", err)
	}

	pool, err := db.OpenPool(ctx, cfg.DatabaseAppURL)
	if err != nil {
		return fmt.Errorf("failed to open database pool: %w", err)
	}
	defer pool.Close()
	// written as a quotient, so that huge values cannot overflow
	size := int(pool.Config().MaxConns)
	if size < connsBesideWorkers || cfg.JobWorkers > (size-connsBesideWorkers)/connsPerWorker {
		logger.WarnContext(ctx, "database pool is smaller than the job workers need",
			slog.Int(logging.KeyPoolSize, size), slog.Int(logging.KeyWorkers, cfg.JobWorkers))
	}

	proxies, err := cfg.ProxyNetworks()
	if err != nil {
		return fmt.Errorf("failed to read the trusted proxies: %w", err)
	}

	listenConfig := net.ListenConfig{}
	apiListener, err := listenConfig.Listen(ctx, "tcp", cfg.APIAddress)
	if err != nil {
		return fmt.Errorf("failed to listen on %q: %w", cfg.APIAddress, err)
	}
	internalListener, err := listenConfig.Listen(ctx, "tcp", cfg.InternalAddress)
	if err != nil {
		return errors.Join(fmt.Errorf("failed to listen on %q: %w", cfg.InternalAddress, err), apiListener.Close())
	}

	registry := prometheus.NewRegistry()
	authService := auth.NewService(auth.Config{
		IssuerURL:         cfg.OIDCIssuerURL,
		ClientID:          cfg.OIDCClientID,
		ClientSecret:      cfg.OIDCClientSecret,
		RedirectURL:       cfg.OIDCRedirectURL,
		AllowedSubs:       cfg.OIDCAllowedSubs,
		CookieSecure:      cfg.CookieSecure,
		SessionSlidingTTL: cfg.SessionSlidingTTL,
		SessionMaxTTL:     cfg.SessionMaxTTL,
		AuthRateLimit:     cfg.AuthRateLimit,
	}, auth.NewPGStore(pool).WithRules(loadedRules), logger, registry)

	weatherMetrics := weather.NewMetrics(registry)
	awcClient := weather.NewAWCClient(weather.AWCConfig{
		BaseURL:              cfg.AWCBaseURL,
		Timeout:              cfg.AWCTimeout,
		MetarCacheMargin:     cfg.AWCMetarCacheMargin,
		MetarCacheMax:        cfg.AWCMetarCacheMax,
		MetarDefaultInterval: cfg.AWCMetarDefaultInterval,
		TafTTL:               cfg.AWCTafCacheTTL,
		CacheRecheck:         cfg.AWCCacheRecheck,
		MaxConcurrency:       cfg.AWCMaxConcurrency,
		RequestsPerMinute:    cfg.AWCRequestsPerMinute,
		RequestBurst:         cfg.AWCRequestBurst,
		Logger:               logger,
	}, weatherMetrics)
	briefingService := briefing.NewService(pool, loadedRules, awcClient, weatherMetrics, Version, logger).
		WithMaxStations(cfg.BriefingMaxStations).
		WithRefreshWindow(cfg.DepartureRefreshWindow)

	jobWorker := briefing.NewJobWorker(briefingService, briefing.JobConfig{
		Workers:          cfg.JobWorkers,
		PollInterval:     cfg.JobPollInterval,
		LeaseTTL:         cfg.JobLeaseTTL,
		RenewInterval:    cfg.JobRenewInterval,
		SweepInterval:    cfg.JobSweepInterval,
		MaxAttempts:      cfg.JobMaxAttempts,
		MaxAge:           cfg.JobMaxAge,
		Retention:        cfg.JobRetention,
		RefreshCooldown:  cfg.JobRefreshCooldown,
		MaxQueuedPerUser: cfg.JobMaxQueuedPerUser,
		MaxQueued:        cfg.JobMaxQueued,
	}, briefing.NewJobMetrics(registry))

	apiHandler := api.NewHandler(pool, logger).WithBriefingService(briefingService).WithJobWorker(jobWorker)
	servers := transport.New(
		logger,
		apiHandler.WithOperatorText(cfg.OperatorText),
		transport.WithAuth(authService),
		transport.WithRegistry(registry),
		transport.WithTrustedProxies(proxies),
		transport.WithStatusFunc(func(reqCtx context.Context) (api.SystemStatusResponse, error) {
			return api.SeedStatus(reqCtx, pool, time.Now().UTC())
		}),
	)
	servers.Internal.GET("/readyz", readyzHandler(logger, pool))

	logger.InfoContext(ctx, "starting",
		slog.String(logging.KeyVersion, Version), slog.String(logging.KeyGitsha, Gitsha))
	err = serveWithWorker(ctx, jobWorker.Run, func(serveCtx context.Context) error {
		return servers.Serve(serveCtx, apiListener, internalListener)
	})
	logger.InfoContext(ctx, "stopped")
	if err != nil {
		return fmt.Errorf("failed to serve: %w", err)
	}
	return nil
}

// serveWithWorker runs the job worker and the HTTP servers until ctx ends or a server fails. On shutdown the
// worker stops and releases its jobs before the servers are told to drain. Both have returned when it returns.
func serveWithWorker(ctx context.Context, work func(context.Context), serve func(context.Context) error) error {
	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	serveCtx, stopServing := context.WithCancel(context.WithoutCancel(ctx))
	defer stopServing()

	var worker sync.WaitGroup
	worker.Go(func() {
		defer stopServing()
		work(workerCtx)
	})
	err := serve(serveCtx)
	stopWorker()
	worker.Wait()
	return err
}

func readyzHandler(logger *slog.Logger, pool *pgxpool.Pool) echo.HandlerFunc {
	return readyzCheckHandler(logger, func(ctx context.Context) error {
		return db.CheckSchemaReady(ctx, pool)
	})
}

func readyzCheckHandler(logger *slog.Logger, check func(context.Context) error) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if err := check(c.Request().Context()); err != nil {
			logger.ErrorContext(c.Request().Context(), "readiness check failed", slog.Any(logging.KeyError, err))
			return c.JSON(http.StatusServiceUnavailable, api.Error{
				Message: http.StatusText(http.StatusServiceUnavailable),
			})
		}
		return c.JSON(http.StatusOK, api.Health{Status: api.Ok})
	}
}
