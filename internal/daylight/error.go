package daylight

import "errors"

var (
	// ErrInvalidCoordinates is returned when latitude or longitude is non-finite or out of range.
	ErrInvalidCoordinates = errors.New("invalid aerodrome coordinates")
	// ErrPolarSingularity is returned when the sun never crosses the requested zenith angle on the date.
	ErrPolarSingularity = errors.New("polar day or night singularity")
	// ErrInvalidDate is returned when the requested UTC date is zero.
	ErrInvalidDate = errors.New("invalid utc date")
)
