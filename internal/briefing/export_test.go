package briefing

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// FetchAndParseStationsForTest exposes fetchAndParseStations to external tests.
// ctx: Parent request context.
// s: Briefing service under test.
// selected: Selected weather stations to fetch.
// nowUTC: Injected UTC evaluation timestamp.
// windowStarts: Earliest window start by station, none asks for no replaced TAF.
func FetchAndParseStationsForTest(
	ctx context.Context,
	s *Service,
	selected []weather.SelectedStation,
	nowUTC time.Time,
	windowStarts map[string]time.Time,
) []StationReportInput {
	return s.fetchAndParseStations(ctx, selected, windowStarts, nowUTC)
}

// ReplacedTafForTest reads the answer for the replaced TAF into a station report as a briefing run does.
// rep: Station report which receives the answer.
// taf: TAF answer.
// tafErr: Error of the TAF fetch.
// nowUTC: Injected UTC time of the run.
func ReplacedTafForTest(rep *StationReportInput, taf weather.FetchResult, tafErr error, nowUTC time.Time) {
	s := &Service{logger: slog.New(slog.DiscardHandler)}
	rep.Replaced = s.readReplacedTaf(context.Background(), rep.Selected.Station.ICAO, taf, tafErr, nowUTC)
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

// CruiseSpeedForTest exposes cruiseTable and cruiseSpeed for tests.
// aircraft: Cruise data of the type.
// setting: Key of a cruise profile.
// altitudeFt: Level of a leg in feet.
func CruiseSpeedForTest(aircraft *AircraftInput, setting string, altitudeFt int) (float64, string, bool) {
	speed := cruiseSpeed(cruiseTable(aircraft, setting), aircraft.CruiseDefault.TASKt, altitudeFt)
	return speed.tasKt, speed.source, speed.aboveTable
}

// CoverAsPairForTest reports whether a TAF and the newer one which replaces it cover a span together.
// old: The TAF valid now.
// newest: The newer TAF.
// from: The start of the span.
// to: The end of the span.
// nowUTC: The evaluation time.
func CoverAsPairForTest(old, newest *weather.Taf, from, to, nowUTC time.Time) bool {
	return coverAsPair(old, newest, from, to, nowUTC, nowUTC)
}

// ExpectedTafForTest exposes expectedTaf with a forecast due 50 min after its issue time and newest counting alone.
// st: The station of the TAF.
// newest: The newest TAF of the station, nil without one.
// windowStart: The start of the flight window.
// windowEnd: The end of the flight window.
// nowUTC: The evaluation time.
func ExpectedTafForTest(
	st weather.Station,
	newest *weather.Taf,
	windowStart, windowEnd, nowUTC time.Time,
) (bool, *time.Time) {
	return expectedTaf(st, newest, false, windowStart, windowEnd, nowUTC, 50*time.Minute)
}

// EvaluateWithWindowsForTest evaluates a route after giving its aerodromes the windows of buildEvalInput.
// in: Evaluation input whose aerodromes have a target time and at most one report per station.
func EvaluateWithWindowsForTest(in EvalInput) (EvalResult, error) {
	loaded, reports := loadedForTest(in)
	loaded.route = &RoutePreview{}
	return Evaluate(buildEvalInput(loaded, reports, in.Rules, DefaultMaxStations))
}

func loadedForTest(in EvalInput) (loadedEvalInputs, []StationReportInput) {
	loaded := loadedEvalInputs{
		nowUTC: in.NowUTC, etdUTC: in.ETD, effectiveBefore: in.ETDBeforeMin, effectiveAfter: in.ETDAfterMin,
		timeDisplay: in.TimeDisplay, seed: in.Seed, minima: in.Minima, aircraft: in.Aircraft,
	}
	var reports []StationReportInput
	for _, ad := range in.Aerodromes {
		aerodrome := loadedAerodrome{
			role: ad.Role, ref: ad.Aerodrome, runways: ad.Runways, target: &ad.TargetTime,
			missingPinnedStations: ad.MissingPinnedStations, stationsOverLimit: ad.StationsOverLimit,
			outOfSeed: ad.OutOfSeed, sameAsDestination: ad.SameAsDestination,
		}
		if ad.NoArrivalTime {
			aerodrome.target = nil
		}
		for _, report := range ad.Stations {
			aerodrome.selectedStations = append(aerodrome.selectedStations, report.Selected)
			reports = append(reports, report)
		}
		loaded.aerodromes = append(loaded.aerodromes, aerodrome)
	}
	return loaded, reports
}

// KeepsBriefingForTest applies the outage rule to a run, with the briefing of an earlier one as the shown one.
// shown: Evaluation input of the run which wrote the shown briefing.
// run: Evaluation input of the refresh.
func KeepsBriefingForTest(shown, run EvalInput) (bool, error) {
	evaluate := func(in EvalInput) (evaluatedFlight, EvalInput, error) {
		s := &Service{rules: in.Rules, maxStations: DefaultMaxStations}
		loaded, reports := loadedForTest(in)
		out, err := s.evaluateLoaded(loaded, reports)
		return out, buildEvalInput(loaded, reports, in.Rules, DefaultMaxStations), err
	}
	before, _, err := evaluate(shown)
	if err != nil {
		return false, err
	}
	after, current, err := evaluate(run)
	if err != nil {
		return false, err
	}
	return keepsBriefing(SnapshotDetail{
		FlightParams: before.flightParams,
		Computed:     before.evalRes.Computed,
		Inputs:       before.evalRes.Inputs,
		References:   before.evalRes.References,
		NotChecked:   before.evalRes.NotChecked,
		InputsStatus: before.evalRes.InputsStatus,
	}, after, current), nil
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

// RateFlightForTest exposes rateFlight to external tests.
// aerodromes: Aerodromes of the flight.
// findings: Findings to rate them by.
func RateFlightForTest(aerodromes []AerodromeEvalInput, findings []Finding) error {
	_, _, _, err := rateFlight(aerodromes, findings, false)
	return err
}

// ReportsForTest reads fetched answers into a station report as a briefing run does.
// rep: Station report which receives the METAR and the TAF.
// metar: METAR answer.
// metarErr: Error of the METAR fetch.
// taf: TAF answer.
// tafErr: Error of the TAF fetch.
// nowUTC: Injected UTC time of the run.
func ReportsForTest(
	rep *StationReportInput,
	metar weather.FetchResult,
	metarErr error,
	taf weather.FetchResult,
	tafErr error,
	nowUTC time.Time,
) {
	s := &Service{logger: slog.New(slog.DiscardHandler)}
	s.applyMetarFetchResult(context.Background(), rep, metar, metarErr, nowUTC)
	s.applyTafFetchResult(context.Background(), rep, taf, tafErr, nowUTC)
}

// SnapshotSourcesForTest exposes snapshotSources to external tests.
// inputs: Weather inputs of a snapshot.
// refs: References of the snapshot.
// aerodromes: Aerodromes of a route, empty for a quick check.
func SnapshotSourcesForTest(
	inputs []SnapshotInput,
	refs []SnapshotReference,
	aerodromes []AerodromeRating,
) []DataSource {
	return snapshotSources(inputs, refs, aerodromes)
}

// StationStatusForTest exposes stationStatus to external tests.
// report: The fetched reports of a station.
// nowUTC: Injected UTC time of the run.
func StationStatusForTest(report StationReportInput, nowUTC time.Time) string {
	return stationStatus(report, nowUTC)
}

// CarryOverForTest exposes carryOver to external tests.
// shown: The shown briefing of the flight.
// reports: The answers of a run.
// nowUTC: Injected UTC time of the run.
// loadedRules: The rules of the run.
func CarryOverForTest(
	shown SnapshotDetail,
	reports []StationReportInput,
	nowUTC time.Time,
	loadedRules *rules.Rules,
) []StationReportInput {
	return carryOver(shown, reports, nowUTC, loadedRules.MetarStaleAfterMin())
}

// SummaryForTest exposes formatInputsStatusSummary to external tests.
// missing: The gaps of the briefing.
// now: Injected UTC time of the evaluation.
func SummaryForTest(missing []InputsStatusMissingItem, now time.Time) string {
	return formatInputsStatusSummary(missing, nil, 0, now)
}

// CarriedRunForTest evaluates the answers of a run as a job does after the shown briefing, with its reports carried
// over, and returns what the next run would be shown.
// shown: The shown briefing, empty before the first run.
// in: The answers of the run.
func CarriedRunForTest(shown SnapshotDetail, in EvalInput) (SnapshotDetail, error) {
	out, _, err := jobRunForTest(shown, in)
	if err != nil {
		return SnapshotDetail{}, err
	}
	// as stored and read again, so that the next run sees no more than a briefing holds
	stored, err := json.Marshal(SnapshotDetail{ //nolint:musttag // the stored parts have tags of their own
		Overall:      out.evalRes.Overall,
		Aerodromes:   out.evalRes.Aerodromes,
		Deciding:     out.evalRes.Deciding,
		Computed:     out.evalRes.Computed,
		FlightParams: out.flightParams,
		Inputs:       out.evalRes.Inputs,
		References:   out.evalRes.References,
		NotChecked:   out.evalRes.NotChecked,
		InputsStatus: out.evalRes.InputsStatus,
		Findings:     out.evalRes.Findings,
	})
	if err != nil {
		return SnapshotDetail{}, fmt.Errorf("failed to store the briefing: %w", err)
	}
	var read SnapshotDetail
	err = json.Unmarshal(stored, &read) //nolint:musttag // as above
	return read, err
}

// KeepsShownForTest reports whether a refresh with these answers keeps the shown briefing.
// shown: The shown briefing.
// in: The answers of the refresh.
func KeepsShownForTest(shown SnapshotDetail, in EvalInput) (bool, error) {
	out, current, err := jobRunForTest(shown, in)
	if err != nil {
		return false, err
	}
	return keepsBriefing(shown, out, current), nil
}

// jobRunForTest is the evaluation of a run, and the input of its answers.
func jobRunForTest(shown SnapshotDetail, in EvalInput) (evaluatedFlight, EvalInput, error) {
	s := &Service{rules: in.Rules, maxStations: DefaultMaxStations}
	loaded, reports := loadedForTest(in)
	if in.FlightKind == FlightKindRoute {
		loaded.route = &RoutePreview{}
	}
	if shown.Findings != nil {
		loaded.shown = &shown
	}
	out, err := s.evaluateLoaded(loaded, carryOver(shown, reports, in.NowUTC, in.Rules.MetarStaleAfterMin()))
	return out, buildEvalInput(loaded, reports, in.Rules, DefaultMaxStations), err
}

// MapSeedStationsForTest exposes mapSeedStations to external tests.
// logger: Logger of the service.
// rows: Station rows of the reference data.
func MapSeedStationsForTest(logger *slog.Logger, rows []sqlc.ReferenceStation) []weather.Station {
	return mapSeedStations(context.Background(), logger, rows)
}
