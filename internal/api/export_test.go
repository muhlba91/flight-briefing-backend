package api

import (
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
)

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

// SnapshotInputsForTest exposes mapAPISnapshotInputs for tests.
// inputs: Weather inputs of a snapshot.
func SnapshotInputsForTest(inputs []briefing.SnapshotInput) []SnapshotInput {
	return mapAPISnapshotInputs(inputs)
}
