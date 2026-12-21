package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// User represents the authenticated application user persisted in PostgreSQL.
type User struct {
	// ID is the user's UUID.
	ID uuid.UUID
	// OIDCSub is the user's OIDC subject identifier.
	OIDCSub string
	// Email is the user's email address.
	Email string
	// IsNew is true when the user row was created during this login.
	IsNew bool
}

// CreateSessionInput holds the parameters required to insert a new server-side session row.
type CreateSessionInput struct {
	// UserID is the owning user's UUID.
	UserID uuid.UUID
	// TokenHash is the lowercase hex SHA-256 hash of the opaque session cookie token.
	TokenHash string
	// CSRFToken is the per-session CSRF token.
	CSRFToken string
	// ExpiresAt is the initial sliding expiration timestamp.
	ExpiresAt time.Time
	// HardExpiresAt is the absolute maximum expiration timestamp.
	HardExpiresAt time.Time
}

// Store defines the persistence operations required by the authentication service.
type Store interface {
	// UpsertUserAndBootstrap upserts the user and seeds default settings, pins and profiles on first login.
	UpsertUserAndBootstrap(ctx context.Context, oidcSub string, email string) (User, error)
	// CreateSession stores a new server-side session row.
	CreateSession(ctx context.Context, input CreateSessionInput) (Session, error)
	// GetActiveSession looks up a non-revoked, non-expired session by its token hash.
	GetActiveSession(ctx context.Context, tokenHash string) (Session, error)
	// TouchSession updates last_seen_at and slides expires_at up to hard_expires_at.
	TouchSession(ctx context.Context, sessionID uuid.UUID, userID uuid.UUID, newExpiresAt time.Time) error
	// RevokeSession marks a session as revoked.
	RevokeSession(ctx context.Context, sessionID uuid.UUID, userID uuid.UUID) error
}

// PGStore implements Store against PostgreSQL using pgxpool and sqlc queries.
type PGStore struct {
	pool  *pgxpool.Pool
	rules *rules.Rules
}

// NewPGStore creates a PostgreSQL-backed authentication store.
// pool: The PostgreSQL connection pool; may be nil in unit tests.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

// WithRules configures the validated briefing rules used when seeding default personal minima for new users.
// loadedRules: The validated briefing rules; when nil, embedded rules are loaded on demand.
func (s *PGStore) WithRules(loadedRules *rules.Rules) *PGStore {
	s.rules = loadedRules
	return s
}

// UpsertUserAndBootstrap creates or updates the user and bootstraps default records on first login in one transaction.
// ctx: The request context.
// oidcSub: The OIDC subject identifier from the verified ID token.
// email: The email address from the ID token.
func (s *PGStore) UpsertUserAndBootstrap(ctx context.Context, oidcSub string, email string) (User, error) {
	if s.pool == nil {
		return User{}, ErrDatabaseUnavailable
	}

	var result User
	err := db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		userID, idErr := uuid.NewV7()
		if idErr != nil {
			return fmt.Errorf("failed to generate user id: %w", idErr)
		}
		row, upsertErr := q.UpsertUser(txCtx, sqlc.UpsertUserParams{
			ID:      userID,
			OidcSub: oidcSub,
			Email:   email,
		})
		if upsertErr != nil {
			return fmt.Errorf("failed to upsert user: %w", upsertErr)
		}

		// ON CONFLICT keeps the existing row ID, so equality atomically identifies a first login
		isNew := row.ID == userID
		if isNew {
			if bootErr := bootstrapNewUser(txCtx, q, row.ID, s.rules); bootErr != nil {
				return bootErr
			}
		}

		result = User{
			ID:      row.ID,
			OIDCSub: row.OidcSub,
			Email:   row.Email,
			IsNew:   isNew,
		}
		return nil
	})
	if err != nil {
		return User{}, fmt.Errorf("failed to upsert and bootstrap user: %w", err)
	}
	return result, nil
}

func bootstrapNewUser(ctx context.Context, q *sqlc.Queries, userID uuid.UUID, loadedRules *rules.Rules) error {
	if loadedRules == nil {
		var loadErr error
		loadedRules, loadErr = rules.Load()
		if loadErr != nil {
			return fmt.Errorf("failed to load briefing rules for new user: %w", loadErr)
		}
	}
	if _, err := q.EnsureSettings(ctx, userID); err != nil {
		return fmt.Errorf("failed to initialize user settings: %w", err)
	}
	if err := q.CopyDefaultStationPinsForUser(ctx, userID); err != nil {
		return fmt.Errorf("failed to copy default station pins: %w", err)
	}

	pilotBytes, pilotHash, err := profiles.CanonicalJSON(profiles.DefaultPilotData())
	if err != nil {
		return fmt.Errorf("failed to encode default pilot profile: %w", err)
	}
	pilotID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("failed to generate pilot revision id: %w", err)
	}
	if _, err = q.CreatePilotProfileRevision(ctx, sqlc.CreatePilotProfileRevisionParams{
		ID:       pilotID,
		UserID:   userID,
		Data:     pilotBytes,
		DataHash: pilotHash,
	}); err != nil {
		return fmt.Errorf("failed to seed default pilot profile: %w", err)
	}

	minimaBytes, minimaHash, err := profiles.CanonicalJSON(profiles.DefaultPersonalMinimaFromRules(loadedRules))
	if err != nil {
		return fmt.Errorf("failed to encode default personal minima: %w", err)
	}
	minimaID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("failed to generate minima revision id: %w", err)
	}
	if _, err = q.CreatePersonalMinimaRevision(ctx, sqlc.CreatePersonalMinimaRevisionParams{
		ID:       minimaID,
		UserID:   userID,
		Data:     minimaBytes,
		DataHash: minimaHash,
	}); err != nil {
		return fmt.Errorf("failed to seed default personal minima: %w", err)
	}
	return nil
}

// CreateSession inserts a new server-side session row into app.session.
// ctx: The request context.
// input: The hashed session token, CSRF token, user ID and expiration timestamps.
func (s *PGStore) CreateSession(ctx context.Context, input CreateSessionInput) (Session, error) {
	if s.pool == nil {
		return Session{}, ErrDatabaseUnavailable
	}
	sessionID, err := uuid.NewV7()
	if err != nil {
		return Session{}, fmt.Errorf("failed to generate session id: %w", err)
	}
	row, err := sqlc.New(s.pool).CreateSession(ctx, sqlc.CreateSessionParams{
		ID:            sessionID,
		UserID:        input.UserID,
		TokenHash:     input.TokenHash,
		CsrfToken:     input.CSRFToken,
		ExpiresAt:     input.ExpiresAt,
		HardExpiresAt: input.HardExpiresAt,
	})
	if err != nil {
		return Session{}, fmt.Errorf("failed to create session: %w", err)
	}
	return Session{
		ID:            row.ID,
		UserID:        row.UserID,
		CSRFToken:     row.CsrfToken,
		LastSeenAt:    row.LastSeenAt,
		ExpiresAt:     row.ExpiresAt,
		HardExpiresAt: row.HardExpiresAt,
	}, nil
}

// GetActiveSession retrieves a valid, non-revoked session matching tokenHash.
// ctx: The request context.
// tokenHash: The lowercase hex SHA-256 digest of the session cookie value.
func (s *PGStore) GetActiveSession(ctx context.Context, tokenHash string) (Session, error) {
	if s.pool == nil {
		return Session{}, ErrDatabaseUnavailable
	}
	row, err := sqlc.New(s.pool).GetActiveSessionByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Session{}, ErrSessionNotFound
		}
		return Session{}, fmt.Errorf("failed to load session: %w", err)
	}
	return Session{
		ID:            row.ID,
		UserID:        row.UserID,
		OIDCSub:       row.OidcSub,
		Email:         row.Email,
		CSRFToken:     row.CsrfToken,
		LastSeenAt:    row.LastSeenAt,
		ExpiresAt:     row.ExpiresAt,
		HardExpiresAt: row.HardExpiresAt,
	}, nil
}

// TouchSession updates last_seen_at and slides expires_at without exceeding hard_expires_at.
// ctx: The request context.
// sessionID: The session UUID.
// userID: The owning user's UUID.
// newExpiresAt: The requested sliding expiration timestamp.
func (s *PGStore) TouchSession(
	ctx context.Context,
	sessionID uuid.UUID,
	userID uuid.UUID,
	newExpiresAt time.Time,
) error {
	if s.pool == nil {
		return ErrDatabaseUnavailable
	}
	if err := sqlc.New(s.pool).TouchSession(ctx, sqlc.TouchSessionParams{
		ID:           sessionID,
		UserID:       userID,
		NewExpiresAt: newExpiresAt,
	}); err != nil {
		return fmt.Errorf("failed to touch session: %w", err)
	}
	return nil
}

// RevokeSession revokes the specified user session in PostgreSQL.
// ctx: The request context.
// sessionID: The session UUID.
// userID: The owning user's UUID.
func (s *PGStore) RevokeSession(ctx context.Context, sessionID uuid.UUID, userID uuid.UUID) error {
	if s.pool == nil {
		return ErrDatabaseUnavailable
	}
	if err := sqlc.New(s.pool).RevokeSession(ctx, sqlc.RevokeSessionParams{
		ID:     sessionID,
		UserID: userID,
	}); err != nil {
		return fmt.Errorf("failed to revoke session: %w", err)
	}
	return nil
}
