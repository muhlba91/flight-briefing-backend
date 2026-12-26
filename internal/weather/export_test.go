package weather

import "time"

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
