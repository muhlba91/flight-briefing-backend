package api

import "time"

// ConflictError exposes conflictError for tests.
// err: Failure of a save.
func ConflictError(err error) (Error, bool) {
	return conflictError(err)
}

// RetryAfterSeconds exposes retryAfterSeconds for tests.
// after: Wait to convert.
func RetryAfterSeconds(after time.Duration) int {
	return retryAfterSeconds(after)
}
