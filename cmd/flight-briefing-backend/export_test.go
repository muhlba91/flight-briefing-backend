package main

import (
	"context"
	"io"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
)

// ServeWithWorker exposes serveWithWorker to tests.
// ctx: The context whose end starts the shutdown.
// work: The worker, which returns after its context ends.
// serve: The servers, which return after their context ends.
func ServeWithWorker(ctx context.Context, work func(context.Context), serve func(context.Context) error) error {
	return serveWithWorker(ctx, work, serve)
}

// ReadyzHandler exposes readyzHandler to tests.
// logger: The logger for readiness check failures.
// pool: The PostgreSQL connection pool to inspect.
func ReadyzHandler(logger *slog.Logger, pool *pgxpool.Pool) echo.HandlerFunc {
	return readyzHandler(logger, pool)
}

// ReadyzCheckHandler exposes readyzCheckHandler to unit tests.
// logger: The logger for readiness check failures.
// check: The readiness check callback.
func ReadyzCheckHandler(logger *slog.Logger, check func(context.Context) error) echo.HandlerFunc {
	return readyzCheckHandler(logger, check)
}

// Run exposes run to tests.
// ctx: The context of the command.
// args: The arguments of the program, starting with the command.
// stdout: The writer of the standard output.
// stderr: The writer of the standard error.
func Run(ctx context.Context, args []string, stdout io.Writer, stderr io.Writer) (io.Writer, error) {
	return run(ctx, args, stdout, stderr)
}
