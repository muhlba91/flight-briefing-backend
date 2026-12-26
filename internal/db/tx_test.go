package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
)

func openTxPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	_, appURL := requireTestDBURLs(t)
	return openReachablePool(context.Background(), t, appURL)
}

func TestWithTx_Limit(t *testing.T) {
	pool := openTxPool(t)
	sleep := func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT pg_sleep(30)`)
		return err
	}

	t.Run("sets the limit in PostgreSQL, also for a single statement", func(t *testing.T) {
		var single, inTx string
		require.NoError(t, pool.QueryRow(context.Background(), `SHOW transaction_timeout`).Scan(&single))
		require.NoError(t, db.WithTx(context.Background(), pool, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SHOW transaction_timeout`).Scan(&inTx)
		}))
		assert.Equal(t, "10s", single)
		assert.Equal(t, "10s", inTx)
	})

	t.Run("names the limit of PostgreSQL", func(t *testing.T) {
		err := db.WithTx(context.Background(), pool, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL transaction_timeout = 100`); err != nil {
				return err
			}
			return sleep(ctx, tx)
		})

		require.ErrorIs(t, err, db.ErrTxLimit)
		assert.True(t, db.IsTxLimit(err))
	})

	t.Run("names the limit of the process", func(t *testing.T) {
		// takes the whole limit, as the process has no shorter one for tests
		err := db.WithTx(context.Background(), pool, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL transaction_timeout = 0`); err != nil {
				return err
			}
			return sleep(ctx, tx)
		})

		require.ErrorIs(t, err, db.ErrTxLimit)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("a canceled caller is not a limit", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())

		err := db.WithTx(ctx, pool, func(txCtx context.Context, tx pgx.Tx) error {
			cancel()
			return sleep(txCtx, tx)
		})

		require.ErrorIs(t, err, context.Canceled)
		assert.NotErrorIs(t, err, db.ErrTxLimit)
	})

	t.Run("an earlier deadline of the caller is not the limit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		err := db.WithTx(ctx, pool, sleep)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotErrorIs(t, err, db.ErrTxLimit)
	})
}

func TestWithReadTx_ReadsOneState(t *testing.T) {
	pool := openTxPool(t)

	var isolation, readOnly string
	require.NoError(t, db.WithReadTx(context.Background(), pool, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'),
			current_setting('transaction_read_only')`).Scan(&isolation, &readOnly)
	}))

	assert.Equal(t, "repeatable read", isolation)
	assert.Equal(t, "on", readOnly)
}
