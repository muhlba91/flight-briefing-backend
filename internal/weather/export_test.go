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
