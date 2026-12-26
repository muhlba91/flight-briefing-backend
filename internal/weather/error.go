package weather

import "errors"

var (
	// ErrEmptyReport is returned when raw METAR or TAF text is blank.
	ErrEmptyReport = errors.New("empty weather report")
	// ErrInvalidWeatherText is returned when raw weather text contains NUL bytes or invalid UTF-8.
	ErrInvalidWeatherText = errors.New("invalid weather report text")
	// ErrInvalidHeader is returned when the report header lacks a valid ICAO code or structure.
	ErrInvalidHeader = errors.New("invalid weather report header")
	// ErrInvalidTimestamp is returned when a report timestamp cannot be parsed or resolved.
	ErrInvalidTimestamp = errors.New("invalid weather report timestamp")
	// ErrInvalidValidity is returned when a TAF validity window is malformed, inverted, or exceeds 48 hours.
	ErrInvalidValidity = errors.New("invalid taf validity period")
	// ErrNilOrCanceledTaf is returned when evaluating a NIL or CNL TAF.
	ErrNilOrCanceledTaf = errors.New("taf is nil or canceled")
	// ErrNilOrCanceledMetar is returned when evaluating a NIL or CNL METAR.
	ErrNilOrCanceledMetar = errors.New("metar is nil or canceled")
	// ErrInvalidThresholds is returned when required fixed red weather thresholds are missing or invalid.
	ErrInvalidThresholds = errors.New("invalid weather evaluation thresholds")
	// ErrInvalidStation is returned when a station ICAO code is invalid for upstream requests.
	ErrInvalidStation = errors.New("invalid station icao")
	// ErrStationMismatch is returned when an upstream weather report header does not match the requested station.
	ErrStationMismatch = errors.New("upstream weather report station mismatch")
	// ErrResponseTooLarge is returned when an upstream response exceeds MaxAWCResponseBytes.
	ErrResponseTooLarge = errors.New("upstream weather response exceeds size limit")
	// ErrUpstreamStatus is returned when NOAA AWC returns a non-success HTTP status code.
	ErrUpstreamStatus = errors.New("upstream weather service error")
	// ErrRequestWait is returned when a request could not start before the fetch deadline, because of the rate limit
	// or the concurrency limit.
	ErrRequestWait = errors.New("no weather request could start before the fetch deadline")
	// ErrRequestsPaused is returned when NOAA AWC answered with status 429, or when a request was not sent because of
	// the pause which follows.
	ErrRequestsPaused = errors.New("weather requests are paused")
	// ErrNoValidMetar is returned when no valid METAR line is found in a multi-line payload.
	ErrNoValidMetar = errors.New("no valid metar in payload")
	// ErrNoValidTaf is returned when no TAF of a payload can be read.
	ErrNoValidTaf = errors.New("no valid taf in payload")
)

// FutureIssueError is returned when every readable METAR line is issued more than MaxIssueLead after the current time.
type FutureIssueError struct {
	// Lines holds the raw report lines, so that a hazard in them can still be read.
	Lines []string
}

// Error returns the message without the report lines.
func (e *FutureIssueError) Error() string {
	return "report issue time is in the future"
}

// UnreadableTafError is returned when no report of a TAF answer can be read.
type UnreadableTafError struct {
	// Reports holds the raw reports, so that a hazard in them can still be read.
	Reports []string
	err     error
}

// Error returns the message of the last parse error, without the reports.
func (e *UnreadableTafError) Error() string {
	return e.err.Error()
}

// Unwrap returns the last parse error.
func (e *UnreadableTafError) Unwrap() error {
	return e.err
}
