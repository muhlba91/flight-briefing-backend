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

// EncodeSeedRecordsForTest returns the error of encoding one record for the diff.
// record: The record to encode.
// key: The type and the natural key of the record.
func EncodeSeedRecordsForTest(record any, key string) error {
	_, err := encodeSeedRecords([]any{record}, func(any) string { return key })
	return err
}
