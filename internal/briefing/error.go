package briefing

import (
	"errors"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

var (
	// ErrAerodromeNotFound indicates the requested aerodrome ICAO is not in the active reference seed.
	ErrAerodromeNotFound = errors.New("aerodrome not found in active reference seed")
	// ErrNoReferenceData indicates no reference seed is loaded.
	ErrNoReferenceData = errors.New("no reference data is loaded")
	// ErrFlightNotFound indicates the requested flight does not exist for the authenticated user.
	ErrFlightNotFound = errors.New("flight not found")
	// ErrJobNotFound indicates no briefing job, or for a cancel no active one, matches the job, flight and user.
	ErrJobNotFound = errors.New("briefing job not found")
	// ErrRefreshCooldown indicates the last briefing job of the flight succeeded too recently.
	ErrRefreshCooldown = errors.New("briefing refresh cooldown is running")
	// ErrQueueFull indicates a limit of queued briefing jobs is reached.
	ErrQueueFull = errors.New("briefing job queue is full")
	// ErrNoSnapshot indicates the flight has no briefing snapshot of its current values.
	ErrNoSnapshot = errors.New("flight has no briefing snapshot")
	// ErrSnapshotNotFound indicates the requested briefing snapshot does not exist for the flight and user.
	ErrSnapshotNotFound = errors.New("briefing snapshot not found")
	// ErrRegistrationNotFound indicates the referenced aircraft registration does not exist or was deleted.
	ErrRegistrationNotFound = errors.New("aircraft registration not found")
	// ErrInactiveRegistration indicates the referenced aircraft registration is inactive.
	ErrInactiveRegistration = errors.New("aircraft registration is inactive")
	// ErrConflict indicates a concurrent seed edition or flight update conflicted with this operation.
	ErrConflict = errors.New("resource changed concurrently")
	// ErrNilRules indicates the briefing engine was called without validated rules.
	ErrNilRules = errors.New("briefing rules must not be nil")
	// ErrNilPool indicates the briefing service was called without a database pool.
	ErrNilPool = errors.New("database pool must not be nil")

	errUnratedFinding = errors.New("finding belongs to no rated part of the flight")

	errFenceLost          = errors.New("briefing job is no longer held by this run")
	errInputsChanged      = errors.New("briefing inputs changed during the run")
	errRunPanicked        = errors.New("briefing job run panicked")
	errWeatherUnavailable = errors.New("no new weather during an outage")
)

// RetryLaterError wraps ErrRefreshCooldown or ErrQueueFull with the wait before a retry can succeed.
type RetryLaterError struct {
	// Err is the reason of the rejection.
	Err error
	// After is the wait before a retry.
	After time.Duration
}

// Error returns the reason of the rejection.
func (e *RetryLaterError) Error() string { return e.Err.Error() }

// Unwrap returns the reason of the rejection.
func (e *RetryLaterError) Unwrap() error { return e.Err }

// ValidationError carries structured validation messages returned on HTTP 422 responses.
type ValidationError struct {
	// Messages holds one or more field validation messages.
	Messages []profiles.Message
}

// Error returns a concise summary of the validation failure.
func (e *ValidationError) Error() string {
	if len(e.Messages) > 0 {
		return e.Messages[0].Message
	}
	return "validation failed"
}
