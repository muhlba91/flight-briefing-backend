package briefing

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// FetchAndParseStationsForTest exposes fetchAndParseStations to external tests.
// ctx: Parent request context.
// s: Briefing service under test.
// selected: Selected weather stations to fetch.
// nowUTC: Injected UTC evaluation timestamp.
func FetchAndParseStationsForTest(
	ctx context.Context,
	s *Service,
	selected []weather.SelectedStation,
	nowUTC time.Time,
) []StationReportInput {
	return s.fetchAndParseStations(ctx, selected, nowUTC)
}

// IntervalsOverlapOutOfValidityForTest exposes intervalsOverlapOutOfValidity to external tests.
// aStart: Start of the out-of-validity interval.
// aEnd: End of the out-of-validity interval.
// bStart: Start of the evaluation window.
// bEnd: End of the evaluation window.
func IntervalsOverlapOutOfValidityForTest(aStart, aEnd, bStart, bEnd time.Time) bool {
	return intervalsOverlapOutOfValidity(aStart, aEnd, bStart, bEnd)
}

// SetJobTxLimitForTest shortens the limit of the worker's statements outside a transaction.
// w: Job worker under test.
// limit: New limit of the context.
func SetJobTxLimitForTest(w *JobWorker, limit time.Duration) {
	w.txLimit = limit
}

// PrepareRunForTest loads the inputs and weather of a claimed job.
// ctx: Parent context.
// w: Job worker under test.
// job: Claimed job.
func PrepareRunForTest(ctx context.Context, w *JobWorker, job sqlc.AppBriefingJob) error {
	_, err := w.prepareRun(ctx, w.service, job)
	return err
}

// EnqueueJob queues a job without a cooldown or queue limit.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
// trigger: Snapshot trigger of the job.
func (w *JobWorker) EnqueueJob(
	ctx context.Context,
	userID, flightID uuid.UUID,
	trigger string,
) (sqlc.AppBriefingJob, bool, error) {
	return w.enqueue(ctx, userID, flightID, trigger, nil, nil)
}

// ResolveDefaultETDForTest exposes resolveDefaultETD to external tests.
// nowUTC: Injected UTC timestamp.
// rule: Stored default ETD rule.
func ResolveDefaultETDForTest(nowUTC time.Time, rule *string) time.Time {
	return resolveDefaultETD(nowUTC, rule)
}

// EndGreenAtDeparturePhaseForTest exposes endGreenAtDeparturePhase to external tests.
// findings: Findings of the aerodrome, changed in place.
// ad: Evaluated aerodrome.
// in: Evaluation input with the ETD and the current time.
func EndGreenAtDeparturePhaseForTest(findings []Finding, ad AerodromeEvalInput, in EvalInput) {
	endGreenAtDeparturePhase(findings, ad, in)
}

// CruiseSpeedForTest exposes cruiseTable and cruiseSpeed for tests.
// aircraft: Cruise data of the type.
// setting: Cruise setting of a route file.
// altitudeFt: Level of a leg in feet.
func CruiseSpeedForTest(aircraft *AircraftInput, setting string, altitudeFt int) (float64, string, bool) {
	speed := cruiseSpeed(cruiseTable(aircraft, setting), aircraft.CruiseDefault.TASKt, altitudeFt)
	return speed.tasKt, speed.source, speed.aboveTable
}

// ExpectedTafForTest exposes the start of the first TAF which covers a window.
// st: The station of the TAF.
// windowEnd: The end of the flight window.
// nowUTC: The evaluation time.
func ExpectedTafForTest(st weather.Station, windowEnd, nowUTC time.Time) (bool, *time.Time) {
	return expectedTaf(st, windowEnd, nowUTC)
}

// EvaluateWithWindowsForTest evaluates a route after giving its aerodromes the windows of buildEvalInput.
// in: Evaluation input whose aerodromes have a target time and at most one report per station.
func EvaluateWithWindowsForTest(in EvalInput) (EvalResult, error) {
	loaded := loadedEvalInputs{
		nowUTC: in.NowUTC, etdUTC: in.ETD, effectiveBefore: in.ETDBeforeMin, effectiveAfter: in.ETDAfterMin,
		timeDisplay: in.TimeDisplay, seed: in.Seed, minima: in.Minima, aircraft: in.Aircraft, route: &RoutePreview{},
	}
	var reports []StationReportInput
	for _, ad := range in.Aerodromes {
		aerodrome := loadedAerodrome{role: ad.Role, ref: ad.Aerodrome, runways: ad.Runways, target: &ad.TargetTime}
		for _, report := range ad.Stations {
			aerodrome.selectedStations = append(aerodrome.selectedStations, report.Selected)
			reports = append(reports, report)
		}
		loaded.aerodromes = append(loaded.aerodromes, aerodrome)
	}
	return Evaluate(buildEvalInput(loaded, reports, in.Rules, DefaultMaxStations))
}

// TafReportForTest reads a fetched TAF answer into a station report as a briefing run does.
// rep: Station report which receives the TAF.
// raw: The fetched payload.
// nowUTC: Injected UTC time of the fetch and the evaluation.
func TafReportForTest(rep *StationReportInput, raw string, nowUTC time.Time) {
	s := &Service{logger: slog.New(slog.DiscardHandler)}
	res := weather.FetchResult{Status: weather.FetchStatusOK, RawText: raw, FetchedAt: nowUTC}
	s.applyTafFetchResult(context.Background(), rep, res, nil, nowUTC)
}
