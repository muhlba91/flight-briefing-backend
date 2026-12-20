package logging

import (
	"context"
	"io"
	"log/slog"
)

// Keys of the structured log attributes.
const (
	KeyError       = "error"
	KeyRequestID   = "request_id"
	KeyMethod      = "method"
	KeyPath        = "path"
	KeyRoute       = "route"
	KeyStatus      = "status"
	KeyLatency     = "latency"
	KeyAddress     = "address"
	KeyVersion     = "version"
	KeyGitsha      = "gitsha"
	KeyEvent       = "event"
	KeyReason      = "reason"
	KeyOIDCSub     = "oidc_sub"
	KeyUserID      = "user_id"
	KeyEdition     = "edition"
	KeyValidFrom   = "valid_from"
	KeyValidTo     = "valid_to"
	KeyAerodromes  = "aerodromes"
	KeyRunways     = "runways"
	KeyStations    = "stations"
	KeyDefaultPins = "default_pins"
)

type requestIDKey struct{}

// New returns a logger which writes JSON lines.
// output: The writer of the log lines.
func New(output io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(output, nil))
}

// WithRequestID returns a context which carries the request ID.
// ctx: The parent context.
// id: The ID of the request.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID returns the request ID of the context, empty if it has none.
// ctx: The context of the request.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}
