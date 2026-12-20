package auth

import "errors"

var (
	// ErrOIDCNotConfigured is returned when OIDC issuer, client ID or redirect URL configuration is missing.
	ErrOIDCNotConfigured = errors.New("oidc provider is not configured")
	// ErrSessionNotFound is returned when no active, non-revoked session matches the token hash.
	ErrSessionNotFound = errors.New("session not found")
	// ErrDatabaseUnavailable is returned when the backing database pool is not configured.
	ErrDatabaseUnavailable = errors.New("database is unavailable")
	// ErrEmailMissing is returned when the OIDC ID token lacks a non-empty email claim.
	ErrEmailMissing = errors.New("oidc id token does not contain an email")
)
