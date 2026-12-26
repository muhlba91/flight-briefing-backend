package weather

import "time"

// OverlapsOutOfValidityForTest exposes overlapsOutOfValidity to external tests.
// aStart: Start of the out-of-validity interval.
// aEnd: End of the out-of-validity interval.
// bStart: Start of the evaluation window.
// bEnd: End of the evaluation window.
func OverlapsOutOfValidityForTest(aStart, aEnd, bStart, bEnd time.Time) bool {
	return overlapsOutOfValidity(aStart, aEnd, bStart, bEnd)
}

// PauseEndForTest exposes the end of the pause of the requests.
// c: The client.
func PauseEndForTest(c *AWCClient) time.Time {
	c.pause.mu.Lock()
	defer c.pause.mu.Unlock()
	return c.pause.until
}

// MergeCheckForTest exposes mergeCheck to external tests.
// a: The first rating of the check.
// b: The second rating of the check.
func MergeCheckForTest(a, b CheckRating) CheckRating {
	return mergeCheck(a, b)
}
