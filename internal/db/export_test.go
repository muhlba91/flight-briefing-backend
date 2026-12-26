package db

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenMigrationPoolForTest exposes the pool of the migrations.
// ctx: The context for pool initialization.
// databaseURL: The PostgreSQL connection URL.
func OpenMigrationPoolForTest(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	return openMigrationPool(ctx, databaseURL)
}
