package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/muhlba91/flight-briefing-backend/internal/db/migrations"
)

const (
	defaultPingTimeout = 5 * time.Second
	testDatabaseSuffix = "_test"
)

// OpenPool parses databaseURL and creates a pgx connection pool.
// ctx: The context for pool initialization.
// databaseURL: The PostgreSQL connection URL.
func OpenPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	if strings.TrimSpace(databaseURL) == "" {
		return nil, ErrEmptyDatabaseURL
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create database pool: %w", err)
	}
	return pool, nil
}

// Ping checks that the database pool can reach PostgreSQL within a bounded timeout.
// ctx: The parent context.
// pool: The PostgreSQL connection pool to check.
func Ping(ctx context.Context, pool *pgxpool.Pool) error {
	pingCtx, cancel := context.WithTimeout(ctx, defaultPingTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		return fmt.Errorf("failed to ping database: %w", err)
	}
	return nil
}

// WithTx executes fn inside a single PostgreSQL transaction, rolling back on error or panic.
// ctx: The context for the transaction.
// pool: The PostgreSQL connection pool.
// fn: The callback that runs within the transaction.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err = fn(ctx, tx); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			return errors.Join(err, fmt.Errorf("failed to roll back transaction: %w", rbErr))
		}
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// RequiredSchemaVersion returns the highest SQL migration version embedded in this binary.
func RequiredSchemaVersion() (int64, error) {
	entries, err := fs.ReadDir(migrations.SQLFiles(), ".")
	if err != nil {
		return 0, fmt.Errorf("failed to read embedded sql migrations: %w", err)
	}

	var maxVersion int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		v, parseErr := goose.NumericComponent(entry.Name())
		if parseErr != nil {
			return 0, fmt.Errorf("failed to parse migration version from %q: %w", entry.Name(), parseErr)
		}
		if v > maxVersion {
			maxVersion = v
		}
	}
	return maxVersion, nil
}

// CheckSchemaReady verifies that PostgreSQL is reachable and has applied at least all migrations embedded in
// this binary. A newer schema version is accepted so rolling upgrades continue serving.
// ctx: The parent context.
// pool: The PostgreSQL connection pool to check.
func CheckSchemaReady(ctx context.Context, pool *pgxpool.Pool) error {
	requiredVersion, err := RequiredSchemaVersion()
	if err != nil {
		return fmt.Errorf("failed to determine required schema version: %w", err)
	}

	checkCtx, cancel := context.WithTimeout(ctx, defaultPingTimeout)
	defer cancel()

	var currentVersion int64
	err = pool.QueryRow(
		checkCtx,
		`SELECT COALESCE(MAX(version_id), 0) FROM public.goose_db_version WHERE is_applied = true`,
	).Scan(&currentVersion)
	if err != nil {
		return fmt.Errorf("failed to query applied schema version: %w", err)
	}
	if currentVersion < requiredVersion {
		return fmt.Errorf("%w: current=%d required=%d", ErrSchemaNotReady, currentVersion, requiredVersion)
	}
	return nil
}

// Migrate applies all embedded SQL migrations using databaseURL (owner role).
// ctx: The context for running migrations.
// databaseURL: The PostgreSQL owner connection URL.
// logger: The structured logger passed to goose.
func Migrate(ctx context.Context, databaseURL string, logger *slog.Logger) error {
	pool, err := OpenPool(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err = Ping(ctx, pool); err != nil {
		return err
	}

	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() {
		_ = sqlDB.Close()
	}()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("failed to initialize goose postgres session locker: %w", err)
	}

	opts := []goose.ProviderOption{
		goose.WithDisableGlobalRegistry(true),
		goose.WithSessionLocker(locker),
	}
	if logger != nil {
		opts = append(opts, goose.WithSlog(logger))
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.SQLFiles(), opts...)
	if err != nil {
		return fmt.Errorf("failed to initialize goose provider: %w", err)
	}
	if _, err = provider.Up(ctx); err != nil {
		return fmt.Errorf("failed to apply migrations: %w", err)
	}
	return nil
}

// ValidateTestDatabaseURL ensures databaseURL targets a PostgreSQL database whose name ends with _test.
// databaseURL: The PostgreSQL connection URL to inspect.
func ValidateTestDatabaseURL(databaseURL string) error {
	if strings.TrimSpace(databaseURL) == "" {
		return ErrEmptyDatabaseURL
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return fmt.Errorf("failed to parse test database url: %w", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if dbName == "" || !strings.HasSuffix(dbName, testDatabaseSuffix) {
		return fmt.Errorf("%w: got %q", ErrUnsafeTestDatabase, dbName)
	}
	return nil
}
