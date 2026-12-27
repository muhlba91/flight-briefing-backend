package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
)

var errInvalidLogLevel = errors.New("invalid log level")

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
	KeyStation     = "station"
	KeyStations    = "stations"
	KeyDefaultPins = "default_pins"
	KeyJobID       = "job_id"
	KeyFlightID    = "flight_id"
	KeyAttempt     = "attempt"
	KeyState       = "state"
	KeyStack       = "stack"
	KeyPause       = "pause"
	KeyPoolSize    = "pool_max_conns"
	KeyWorkers     = "job_workers"
)

type requestIDKey struct{}

// ParseLevel parses a log level name (debug, info, warn, error), defaulting empty input to info.
// raw: The log level string from flags or environment variables.
func ParseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("%w: %q (expected debug, info, warn, or error)", errInvalidLogLevel, raw)
	}
}

// New returns a logger which writes JSON lines at info level.
// output: The writer of the log lines.
func New(output io.Writer) *slog.Logger {
	return NewWithLevel(output, slog.LevelInfo)
}

// NewWithLevel returns a logger which writes JSON lines at or above level.
// output: The writer of the log lines.
// level: The minimum log level to emit.
func NewWithLevel(output io.Writer, level slog.Level) *slog.Logger {
	return slog.New(requestIDHandler{slog.NewJSONHandler(output, &slog.HandlerOptions{Level: level})})
}

// requestIDHandler adds the request ID of the context to each line which does not name it itself.
type requestIDHandler struct{ slog.Handler }

// Handle writes the record.
// ctx: The context of the log call.
// record: The log line.
func (h requestIDHandler) Handle(ctx context.Context, record slog.Record) error {
	id := RequestID(ctx)
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == KeyRequestID {
			id = ""
		}
		return id != ""
	})
	if id != "" {
		record = record.Clone()
		record.AddAttrs(slog.String(KeyRequestID, id))
	}
	if err := h.Handler.Handle(ctx, record); err != nil {
		return fmt.Errorf("failed to write the log line: %w", err)
	}
	return nil
}

// WithAttrs returns a handler which adds attrs to each line.
// attrs: The attributes.
func (h requestIDHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := h.Handler.WithAttrs(attrs)
	if slices.ContainsFunc(attrs, func(attr slog.Attr) bool { return attr.Key == KeyRequestID }) {
		return next
	}
	return requestIDHandler{next}
}

// WithGroup returns a handler which puts later attributes into a group.
// name: The name of the group.
func (h requestIDHandler) WithGroup(name string) slog.Handler {
	return requestIDHandler{h.Handler.WithGroup(name)}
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
