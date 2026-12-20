package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
)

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
