package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
)

func TestOpenPool_MigrationsHaveNoTransactionLimit(t *testing.T) {
	ownerURL, _ := requireTestDBURLs(t)
	ctx := context.Background()

	for name, tc := range map[string]struct {
		open func() (string, error)
		want string
	}{
		"app":       {want: "10s", open: func() (string, error) { return shownLimit(ctx, db.OpenPool, ownerURL) }},
		"migration": {want: "0", open: func() (string, error) { return shownLimit(ctx, db.OpenMigrationPoolForTest, ownerURL) }},
	} {
		t.Run(name, func(t *testing.T) {
			limit, err := tc.open()
			require.NoError(t, err)
			assert.Equal(t, tc.want, limit)
		})
	}
}

func shownLimit(
	ctx context.Context,
	open func(context.Context, string) (*pgxpool.Pool, error),
	url string,
) (string, error) {
	pool, err := open(ctx, url)
	if err != nil {
		return "", err
	}
	defer pool.Close()

	var limit string
	err = pool.QueryRow(ctx, `SHOW transaction_timeout`).Scan(&limit)
	return limit, err
}
