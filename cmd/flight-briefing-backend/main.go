package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/configuration"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
)

// Version and Gitsha of the current build.
//
//nolint:gochecknoglobals // set at build time using ldflags
var (
	Version = "local"
	Gitsha  = "unknown"
)

// main is the entry point of the application.
func main() {
	logger := logging.New(os.Stdout)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// the first signal restores the default handling, so that a second one ends the process
	context.AfterFunc(ctx, stop)
	err := run(ctx, logger, os.Args[1:])
	stop()

	if err != nil {
		logger.Error("failed to run", slog.Any(logging.KeyError, err))
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, args []string) error {
	cfg, err := configuration.Parse(args)
	if err != nil {
		return err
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

	logger.InfoContext(ctx, "starting",
		slog.String(logging.KeyVersion, Version), slog.String(logging.KeyGitsha, Gitsha))
	err = transport.New(logger, api.Handler{}).Serve(ctx, apiListener, internalListener)
	logger.InfoContext(ctx, "stopped")
	return err
}
