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

// IsPublicHolidayForTest exposes isPublicHoliday to external tests.
// country: The ISO 3166-1 alpha-2 code.
// day: The time whose UTC date counts.
func IsPublicHolidayForTest(country string, day time.Time) bool {
	return isPublicHoliday(country, day)
}
