package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
)

// LoadSettingsOrEnsure returns the settings of a user and creates the default ones when there are none.
// ctx: Request context.
// q: Queries of the pool or of a transaction.
// userID: User UUID.
func LoadSettingsOrEnsure(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) (sqlc.AppSetting, error) {
	row, err := q.GetSettings(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = q.EnsureSettings(ctx, userID)
	}
	if err != nil {
		return sqlc.AppSetting{}, fmt.Errorf("failed to load settings: %w", err)
	}
	return row, nil
}
