package auth

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type sessionContextKey struct{}

// Session holds the authenticated user and server-side session metadata for a request.
type Session struct {
	// ID is the unique identifier of the session row.
	ID uuid.UUID
	// UserID is the authenticated user's identifier.
	UserID uuid.UUID
	// OIDCSub is the OIDC subject identifier of the authenticated user.
	OIDCSub string
	// Email is the email address of the authenticated user.
	Email string
	// CSRFToken is the per-session secret required in X-CSRF-Token on mutating requests.
	CSRFToken string
	// LastSeenAt is the last activity timestamp stored on the session.
	LastSeenAt time.Time
	// ExpiresAt is the sliding expiration timestamp of the session.
	ExpiresAt time.Time
	// HardExpiresAt is the absolute expiration cap of the session.
	HardExpiresAt time.Time
}

// WithSession returns a derived context carrying session.
// ctx: The parent request context.
// session: The authenticated session to attach.
func WithSession(ctx context.Context, session Session) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, session)
}

// SessionFromContext extracts the authenticated session attached to ctx.
// ctx: The request context.
func SessionFromContext(ctx context.Context) (Session, bool) {
	sess, ok := ctx.Value(sessionContextKey{}).(Session)
	return sess, ok
}
