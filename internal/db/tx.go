package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// TxLimit is the time after which every transaction ends, in the process and in PostgreSQL.
	TxLimit = 10 * time.Second

	pgCodeTransactionTimeout = "25P04"
)

// IsTxLimit reports whether err is a transaction which ran into its limit, in the process or in PostgreSQL. The
// latter also ends a single statement outside WithTx.
// err: The error of a database call.
func IsTxLimit(err error) bool {
	var pgErr *pgconn.PgError
	return errors.Is(err, ErrTxLimit) || (errors.As(err, &pgErr) && pgErr.Code == pgCodeTransactionTimeout)
}

// WithTx executes fn inside a single PostgreSQL transaction, rolling back on error or panic. A transaction
// which runs into its limit fails with ErrTxLimit, and the result of a commit is then unknown.
// ctx: The context for the transaction.
// pool: The PostgreSQL connection pool.
// fn: The callback that runs within the transaction.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return runTx(ctx, pool, pgx.TxOptions{}, fn)
}

// WithReadTx executes fn inside a read-only transaction whose statements all see the same state of the
// database. It has the limit of WithTx.
// ctx: The context for the transaction.
// pool: The PostgreSQL connection pool.
// fn: The callback that runs within the transaction.
func WithReadTx(ctx context.Context, pool *pgxpool.Pool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return runTx(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, fn)
}

// runTx limits the transaction in the process. PostgreSQL limits it through the settings of the pool, which also
// covers a paused process or a lost node, which would otherwise keep its locks or commit late.
func runTx(
	parent context.Context,
	pool *pgxpool.Pool,
	options pgx.TxOptions,
	fn func(ctx context.Context, tx pgx.Tx) error,
) error {
	ctx, cancel := context.WithTimeoutCause(parent, TxLimit, ErrTxLimit)
	defer cancel()

	err := execTx(ctx, pool, options, fn)
	if err == nil {
		return nil
	}
	// the cause tells the limit from a canceled request and from an earlier deadline of the caller
	if errors.Is(context.Cause(ctx), ErrTxLimit) || IsTxLimit(err) {
		return fmt.Errorf("%w: %w", ErrTxLimit, err)
	}
	return err
}

func execTx(
	ctx context.Context,
	pool *pgxpool.Pool,
	options pgx.TxOptions,
	fn func(ctx context.Context, tx pgx.Tx) error,
) error {
	tx, err := pool.BeginTx(ctx, options)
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
