package briefing

import (
	"context"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// FetchAndParseStationsForTest exposes fetchAndParseStations to external tests.
// ctx: Parent request context.
// s: Briefing service under test.
// selected: Selected weather stations to fetch.
// nowUTC: Injected UTC evaluation timestamp.
// bypassCache: Whether to request upstream refresh.
func FetchAndParseStationsForTest(
	ctx context.Context,
	s *Service,
	selected []weather.SelectedStation,
	nowUTC time.Time,
	bypassCache bool,
) []StationReportInput {
	return s.fetchAndParseStations(ctx, selected, nowUTC, bypassCache)
}

// IntervalsOverlapOutOfValidityForTest exposes intervalsOverlapOutOfValidity to external tests.
// aStart: Start of the out-of-validity interval.
// aEnd: End of the out-of-validity interval.
// bStart: Start of the evaluation window.
// bEnd: End of the evaluation window.
func IntervalsOverlapOutOfValidityForTest(aStart, aEnd, bStart, bEnd time.Time) bool {
	return intervalsOverlapOutOfValidity(aStart, aEnd, bStart, bEnd)
}
