package briefing

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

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

// SetJobTxLimitForTest shortens the limit of the worker's transactions.
// w: Job worker under test.
// limit: New limit of the database and the context.
func SetJobTxLimitForTest(w *JobWorker, limit time.Duration) {
	w.txLimit = limit
}

// JobTxForTest runs fn in a transaction of the worker.
// ctx: Parent context.
// w: Job worker under test.
// fn: Statements of the transaction.
func JobTxForTest(ctx context.Context, w *JobWorker, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return w.withTx(ctx, fn)
}
