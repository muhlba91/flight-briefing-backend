package crosswind

import "errors"

// ErrInvalidLimits is returned when required fixed red wind limits are missing or non-positive.
var ErrInvalidLimits = errors.New("invalid fixed wind limits")
