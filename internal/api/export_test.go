package api

import "time"

// RetryAfterSeconds exposes retryAfterSeconds for tests.
// after: Wait to convert.
func RetryAfterSeconds(after time.Duration) int {
	return retryAfterSeconds(after)
}
