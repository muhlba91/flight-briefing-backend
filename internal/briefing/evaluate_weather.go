package briefing

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

type metarEvalMode int

const (
	metarModeContextOnly metarEvalMode = iota
	metarModeEscalation
	metarModePrimary
)

const (
	// maxListedSkippedLines and the byte limits bound the skipped reports which are listed per station. A TAF has
	// the higher limit, as a hazard can be in its last change group.
	maxListedSkippedLines = 3
	maxSkippedMetarBytes  = 200
	maxSkippedTafBytes    = 1000

	capReasonFutureReport  = "weather report with an issue time in the future"
	capReasonTafDates      = "TAF whose validity dates cannot be confirmed"
	capReasonSameTime      = "differing weather reports with the same issue time"
	capReasonUnreadable    = "unreadable TAF"
	capReasonUnknownGroup  = "unrecognized group in weather report"
	capReasonHazard        = "reported hazard without a check"
	capReasonReplacedTaf   = "no forecast until the newest one starts"
	capReasonCarriedPartly = "the earlier briefing listed a gap for this report"
	capReasonNoCoveringTaf = "no covering own or reference TAF for flight window"

	itemSameTime      = "further report with the same issue time"
	conditionSameTime = "with the same issue time"
)

type preparedMetar struct {
	inputID        uuid.UUID
	selected       weather.SelectedStation
	metar          *weather.Metar
	eval           weather.MetarEvalResult
	staleAt        time.Time
	hasUnknownToks bool
	use            metarUsage
	mode           metarEvalMode
}

type preparedTaf struct {
	inputID        uuid.UUID
	selected       weather.SelectedStation
	taf            *weather.Taf
	eval           weather.TafEvalResult
	staleAt        time.Time
	hasUnknownToks bool
	coversWindow   bool
	// distantCovers marks the TAF of a distant pin which counts as one from nearby
	distantCovers bool
}

type aerodromeWeatherContext struct {
	aerodrome       AerodromeEvalInput
	inputs          []SnapshotInput
	notChecked      []NotCheckedItem
	missingItems    []InputsStatusMissingItem
	ratedMetars     []preparedMetar
	overlappingTafs []preparedTaf
	// afterStart and afterEnd bound the time shortly after the window of a departure or quick check, zero elsewhere.
	// Only red conditions of afterMetars and afterTafs count.
	afterStart  time.Time
	afterEnd    time.Time
	afterMetars []preparedMetar
	afterTafs   []preparedTaf
	// coverStart is the time from which a TAF has to cover the window
	coverStart time.Time
	// tafDelay is how long after its issue time a listed TAF is due
	tafDelay      time.Duration
	unratedMetars []readMetar
	// ignoredMetars are those of distant proxies which do not count for the arrival
	ignoredMetars         []preparedMetar
	hasCoveringTaf        bool
	tafSubstitute         string
	maxElevDiffFt         int
	metarSubstitute       string
	requiresCurrentMetar  bool
	hasCurrentOwnOrRefMet bool
	distantOnly           bool
	hasUnknownTokens      bool
	hasUnratedHazards     bool
	// now is the time of the evaluation
	now time.Time
	// what a headline names, see headline. shearClauses are the wind shear on a runway of another station
	hazardClauses, shearClauses                    []string
	unknownGroups                                  []string
	otherMetarUnknownGroups, otherTafUnknownGroups []string
	hasUsableWeather                               bool
	// failedInputs are reports which cannot be trusted, failedCapReason says why they bar green
	failedInputs    []InputsStatusMissingItem
	failedCapReason string
	// replacedCapReason is set when the TAF before the newest one of a station could not be fetched or read
	replacedCapReason   string
	hasUncoveredTaf     bool
	uncoveredTafs       []uncoveredTaf
	weatherGapCapReason string
	// ownMetarDoubtful is set when a line of the METAR answer of the aerodrome itself cannot be read or trusted
	ownMetarDoubtful bool
	otherMetars      []otherReport
	otherTafs        []otherReport
	// ownTafDoubtful is set when a TAF of the aerodrome itself cannot be read or trusted
	ownTafDoubtful bool
	// otherMetarCapReason and otherTafCapReason bar green where the own report is not complete
	otherMetarCapReason string
	otherTafCapReason   string
	// otherRunwayShear bars green while the own METAR is not complete for the surface wind
	otherRunwayShear       bool
	metarStaleAfterMinutes int
}

// uncoveredTaf is a current TAF which misses the flight window or covers only part of it, to be listed as such.
type uncoveredTaf struct {
	stationICAO string
	ahead       bool
	expectedAt  *time.Time
}

type mergedWeatherCheck struct {
	rating    string
	subType   *string
	basis     *string
	callout   string
	capReason string
	// period is the TAF group and its hours which gave the rating, unreadable the group which left it unknown
	period          string
	unreadable      string
	stationICAO     string
	stationCategory string
	sourceKind      string
	elevDiffFt      int
	rawBaseFt       *int
	adjustedCeilFt  *int
	ceilingUnknown  bool
	cloudLabel      string
	visM            *int
	dewSpreadC      *float64
	tempC           *float64
	dewpointC       *float64
	inputIDs        []uuid.UUID
	staleAt         *time.Time
	tafTrendLabel   string
	tafTrendRating  string
	// use limits what a METAR candidate may do, the zero value rates
	use               metarUsage
	sensorMissing     bool
	hasOwnOrRefSource bool
}

func prepareAerodromeWeather(
	ad AerodromeEvalInput,
	in EvalInput,
) aerodromeWeatherContext {
	staleMin := in.Rules.MetarStaleAfterMin()
	mode, requiresMetar := resolveMetarMode(ad, in)

	wctx := aerodromeWeatherContext{
		now:                    in.NowUTC,
		maxElevDiffFt:          in.Rules.ReferenceMaxElevDiffFt(),
		aerodrome:              ad,
		coverStart:             coverageStart(ad.WindowStart, ad.WindowEnd, in.NowUTC),
		tafDelay:               in.Rules.TafPublicationDelay(),
		inputs:                 make([]SnapshotInput, 0, len(ad.Stations)),
		notChecked:             make([]NotCheckedItem, 0),
		missingItems:           make([]InputsStatusMissingItem, 0),
		ratedMetars:            make([]preparedMetar, 0, len(ad.Stations)),
		overlappingTafs:        make([]preparedTaf, 0, len(ad.Stations)),
		requiresCurrentMetar:   requiresMetar,
		metarStaleAfterMinutes: staleMin,
	}

	for _, stICAO := range ad.MissingPinnedStations {
		wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   fmt.Sprintf("pinned station %s not found in active reference seed", stICAO),
			Reason: ReasonMissing,
		})
		wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
			Subject: stICAO,
			Source:  sourceReference,
			Status:  InputStatusMissing,
		})
	}

	for _, st := range ad.StationsOverLimit {
		wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
			ID: mustUUIDv7(),
			Item: fmt.Sprintf(
				"station %s not fetched: a briefing uses at most %d stations",
				st.ICAO,
				in.StationLimit,
			),
			Reason: ReasonMissing,
		})
		// the inputs summary must not call all weather inputs current
		for _, source := range []string{sourceMetar, sourceTaf} {
			if st.SupportsReport(source) {
				wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
					Subject: st.ICAO,
					Source:  source,
					Status:  InputStatusMissing,
				})
			}
		}
	}

	tafThresholds := weather.TafThresholds{
		CeilingRedFt:        in.Rules.CeilingLegalRedFt(),
		VisibilityRedM:      in.Rules.VisibilityLegalRedM(),
		CeilingGreenMinFt:   in.Minima.Data.CeilingAALGreenMinFt,
		VisibilityGreenMinM: int(math.Round(in.Minima.Data.VisibilityGreenMinKm * metersPerKilometer)),
	}

	if ad.Role == RoleQuickCheck || ad.Role == RoleDeparture {
		wctx.afterStart = ad.WindowEnd.UTC()
		// the end of a span is exclusive, and a condition which starts in the last minute counts
		margin := time.Duration(in.Rules.ShortlyAfterWindowMin()) * time.Minute
		wctx.afterEnd = wctx.afterStart.Add(margin + time.Nanosecond)
	}

	for _, sr := range ad.Stations {
		sr.MetarFetchErr, sr.MetarParseErr = classifyReportErrors(sr.MetarFetchErr, sr.MetarParseErr)
		sr.TafFetchErr, sr.TafParseErr = classifyReportErrors(sr.TafFetchErr, sr.TafParseErr)
		processStationReports(&wctx, sr, ad, in.NowUTC, mode, tafThresholds)
	}

	finalizeWeatherContext(&wctx)
	return wctx
}

// processStationReports processes the METAR and the TAF of a station, apart for the aerodrome itself and any other.
func processStationReports(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	own := sr.Selected.Category == weather.StationCategoryOwn
	if sr.MetarFetched || sr.Selected.Station.SupportsReport(sourceMetar) {
		if own {
			processStationMetar(wctx, sr, ad, nowUTC, mode, thresholds)
		} else {
			processOtherMetar(wctx, sr, ad, nowUTC, mode, thresholds)
		}
	}
	if sr.TafFetched || sr.Selected.Station.SupportsReport(sourceTaf) {
		if own {
			processOwnTaf(wctx, sr, ad, nowUTC, thresholds)
		} else {
			processOtherTaf(wctx, sr, ad, nowUTC, thresholds)
		}
	}
}

// classifyReportErrors makes a fetch error for invalid characters a parse error: the answer arrived, so it prevents
// green like any other report which cannot be read.
func classifyReportErrors(fetchErr, parseErr error) (error, error) {
	if errors.Is(fetchErr, weather.ErrInvalidWeatherText) {
		return nil, fetchErr
	}
	return fetchErr, parseErr
}

func resolveMetarMode(ad AerodromeEvalInput, in EvalInput) (metarEvalMode, bool) {
	lead := in.ETD.UTC().Sub(in.NowUTC.UTC())
	isDepOrQuickCheck := ad.Role == RoleQuickCheck || ad.Role == RoleDeparture

	if isDepOrQuickCheck {
		if lead < in.refreshWindow() {
			return metarModePrimary, true
		}
		if lead <= metarEscalationMaxLead {
			return metarModeEscalation, false
		}
		return metarModeContextOnly, false
	}

	// destination and alternate aerodromes never require a METAR to stay green,
	// but include available own or reference METAR as co-primary when target ETA is within 2h
	targetLead := ad.TargetTime.UTC().Sub(in.NowUTC.UTC())
	if targetLead < departurePhaseMaxLead {
		return metarModePrimary, false
	}
	if lead <= dayOfFlightPhaseMaxLead && targetLead <= metarEscalationMaxLead {
		return metarModeEscalation, false
	}
	return metarModeContextOnly, false
}

func newStationSnapshotInput(
	inputID uuid.UUID,
	source string,
	subject string,
	st weather.SelectedStation,
	fetchedAt time.Time,
	nowUTC time.Time,
) SnapshotInput {
	stICAO := st.Station.ICAO
	cat := st.Category
	dist := st.DistanceNM
	brg := st.BearingDeg
	elev := st.ElevDiffFt
	if fetchedAt.IsZero() {
		fetchedAt = nowUTC
	}
	return SnapshotInput{
		ID:              inputID,
		Source:          source,
		Subject:         subject,
		StationICAO:     &stICAO,
		StationCategory: &cat,
		FetchedAt:       fetchedAt.UTC(),
		DistanceNM:      &dist,
		BearingDeg:      &brg,
		ElevDiffFt:      &elev,
	}
}

func recordStationFetchOrParseFailure(
	wctx *aerodromeWeatherContext,
	rec SnapshotInput,
	stationICAO string,
	source string,
	fetchErr error,
	parseErr error,
	rawText string,
) bool {
	if fetchErr != nil {
		rec.Status = InputStatusFailed
		wctx.inputs = append(wctx.inputs, rec)
		recordFetchFailure(wctx, stationICAO, source, fetchErr)
		return true
	}
	if parseErr != nil {
		rec.Status = InputStatusFailed
		recordParseFailure(wctx, rec, stationICAO, source, parseErr, rawText)
		return true
	}
	return false
}

// recordParseFailure lists a report which arrived but gives no usable one.
func recordParseFailure(
	wctx *aerodromeWeatherContext,
	rec SnapshotInput,
	stationICAO string,
	source string,
	parseErr error,
	rawText string,
) {
	// an unreadable TAF can hold any hazard; for a METAR the caller decides by the station
	if source == sourceTaf {
		wctx.hasUnknownTokens = true
	}
	var future *weather.FutureIssueError
	if errors.As(parseErr, &future) {
		raw := rawText
		rec.Payload = &raw
		wctx.inputs = append(wctx.inputs, rec)
		recordFutureLines(wctx, stationICAO, source, future.Lines)
		recordUnreadableReports(wctx, stationICAO, source, future.Unreadable)
		return
	}
	if errors.Is(parseErr, weather.ErrInvalidWeatherText) {
		wctx.inputs = append(wctx.inputs, rec)
		recordUnusableReport(wctx, stationICAO, source, fmt.Sprintf(
			"%s %s (received with invalid characters, use the official briefing)",
			stationICAO,
			strings.ToUpper(source),
		))
		return
	}
	if rawText != "" {
		raw := rawText
		rec.Payload = &raw
	}
	wctx.inputs = append(wctx.inputs, rec)
	recordUnusableReport(wctx, stationICAO, source,
		fmt.Sprintf("%s %s (received, but unreadable)", stationICAO, strings.ToUpper(source)))
	var unreadable *weather.UnreadableReportError
	if errors.As(parseErr, &unreadable) {
		recordUnreadableReports(wctx, stationICAO, source, unreadable.Reports)
	}
}

// recordFetchFailure lists a report which could not be fetched, with its cause and what the pilot can do.
func recordFetchFailure(wctx *aerodromeWeatherContext, stationICAO, source string, fetchErr error) {
	recordUnusableReport(wctx, stationICAO, source, fmt.Sprintf("%s %s (could not be checked: %s)",
		stationICAO, strings.ToUpper(source), fetchFailureCause(fetchErr)))
}

// fetchFailureCause says why a report could not be fetched and what the pilot can do.
func fetchFailureCause(fetchErr error) string {
	const refresh = ", refresh in a minute"
	switch {
	case errors.Is(fetchErr, weather.ErrRequestsPaused):
		return "the weather service asked to wait" + refresh
	case errors.Is(fetchErr, weather.ErrRequestWait):
		return "too many weather requests right now" + refresh
	// before the network failures, which a timeout also is
	case errors.Is(fetchErr, context.DeadlineExceeded):
		return "no answer in time" + refresh
	case errors.Is(fetchErr, weather.ErrUpstreamServer):
		return "the weather service had an error" + refresh
	case errors.Is(fetchErr, weather.ErrUpstreamUnreachable):
		return "the weather service could not be reached" + refresh
	default:
		return "the weather service gave no usable answer, use the official briefing"
	}
}

// recordUnusableReport lists a report of which nothing could be used, also in the missing inputs.
func recordUnusableReport(wctx *aerodromeWeatherContext, stationICAO, source, item string) {
	wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
		Subject: stationICAO,
		Source:  source,
		Status:  InputStatusFailed,
	})
	wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
		ID:     mustUUIDv7(),
		Item:   item,
		Reason: ReasonMissing,
	})
}

func processStationMetar(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) uuid.UUID {
	inputID := mustUUIDv7()
	st := sr.Selected
	stICAO := st.Station.ICAO
	rec := newStationSnapshotInput(
		inputID,
		sourceMetar,
		wctx.aerodrome.Aerodrome.ICAO,
		st,
		sr.MetarFetchedAt,
		nowUTC,
	)
	rec.CarriedOver = sr.MetarCarried

	use := stationMetarUse(wctx.aerodrome.Role, st, mode)
	counts := use != metarNote
	// an unreadable line may be the newest report, whether another one could be read or not
	hasUnreadable := sr.MetarParseErr != nil || (sr.Metar != nil && len(sr.Metar.SkippedUnparseableLines) > 0)
	if hasUnreadable && counts {
		wctx.hasUnknownTokens = true
	}
	// a carried report of which not all is kept may miss such a line
	markDoubtfulOwnMetar(wctx, st, sr, hasUnreadable || sr.MetarCarriedPartly)

	if recordStationFetchOrParseFailure(
		wctx,
		rec,
		stICAO,
		sourceMetar,
		sr.MetarFetchErr,
		sr.MetarParseErr,
		sr.MetarRaw,
	) {
		return inputID
	}
	// before the checks of the chosen report, so that the gap is listed also when that one is stale or NIL
	if sr.Metar != nil {
		recordSkippedMetars(wctx, stICAO, sr.Metar, counts)
		if isIssuedInFuture(sr.Metar.IssuedAtUTC, nowUTC) {
			raw := metarText(sr)
			rec.Status = InputStatusFailed
			rec.Payload = &raw
			wctx.inputs = append(wctx.inputs, rec)
			recordFutureLines(wctx, stICAO, sourceMetar, []string{raw})
			return inputID
		}
	}
	if sr.Metar == nil || sr.Metar.IsNil || sr.Metar.IsCanceled {
		// what follows NIL or CNL can be a hazard
		if sr.Metar != nil && recordUnknownMetarTokens(wctx, stICAO, sr.Metar, counts) && counts {
			wctx.hasUnknownTokens = true
		}
		if sr.Metar != nil {
			rec.IssuedAt = issueTime(sr.Metar.IssuedAtUTC)
		}
		handleMissingMetar(wctx, &rec, st, nowUTC)
		return inputID
	}

	raw := metarText(sr)
	issued := sr.Metar.IssuedAtUTC.UTC()
	staleAt := weather.MetarStaleAt(st.Station, issued, wctx.metarStaleAfterMinutes)
	rec.IssuedAt, rec.ValidTo = &issued, &staleAt
	if raw != "" {
		rec.Payload = &raw
	}

	rec.SameTime = metarTexts(sr.Metar.SameTime)
	reports := append([]*weather.Metar{sr.Metar}, sr.Metar.SameTime...)
	read := readMetar{inputID: inputID, station: st, issued: issued, reports: reports}
	// also while it does not count, as a lost line of it may have barred green
	if sr.MetarCarriedPartly {
		recordCarriedPartly(wctx, stICAO, sourceMetar)
	}

	if !nowUTC.UTC().Before(staleAt) {
		rec.Status = InputStatusStale
		wctx.inputs = append(wctx.inputs, rec)
		recordMissingInput(wctx, stICAO, sourceMetar, InputStatusStale, nil)
		keepStaleMetar(wctx, read)
		return inputID
	}

	rec.Status = InputStatusOK
	wctx.inputs = append(wctx.inputs, rec)
	recordMetarReports(wctx, read, ad, staleAt, use, mode, thresholds)
	return inputID
}

// recordMetarReports takes a current METAR into the rating, or keeps it for the note on what does not rate.
func recordMetarReports(
	wctx *aerodromeWeatherContext,
	m readMetar,
	ad AerodromeEvalInput,
	staleAt time.Time,
	use metarUsage,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	counts := use != metarNote
	if !counts && mode == metarModeContextOnly {
		wctx.unratedMetars = append(wctx.unratedMetars, m)
	}

	// which of several reports with one issue time holds is unknown: the hazards of all count
	for _, metar := range m.reports {
		hasUnknown := recordUnknownMetarTokens(wctx, m.station.Station.ICAO, metar, counts)
		switch {
		case counts:
			recordRatedMetar(wctx, m.inputID, m.station, metar, ad, staleAt, hasUnknown, use, mode, thresholds)
		// one which does not count is either early, which makes it context only, or left out for its distance
		case mode != metarModeContextOnly:
			keepIgnoredMetar(wctx, m.inputID, m.station, metar, ad, thresholds)
		}
	}
}

func keepIgnoredMetar(
	wctx *aerodromeWeatherContext,
	inputID uuid.UUID,
	st weather.SelectedStation,
	metar *weather.Metar,
	ad AerodromeEvalInput,
	thresholds weather.TafThresholds,
) {
	eval, err := evaluateStationMetar(st, metar, ad, thresholds)
	if err != nil {
		return
	}
	wctx.ignoredMetars = append(wctx.ignoredMetars, preparedMetar{
		inputID: inputID, selected: st, metar: metar, eval: eval,
	})
}

// evaluateStationMetar rates a METAR and its trends over the window of the aerodrome.
func evaluateStationMetar(
	st weather.SelectedStation,
	metar *weather.Metar,
	ad AerodromeEvalInput,
	thresholds weather.TafThresholds,
) (weather.MetarEvalResult, error) {
	return weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar:          metar,
		WindowStartUTC: ad.WindowStart.UTC(),
		WindowEndUTC:   ad.WindowEnd.UTC(),
		CoreStartUTC:   ad.CoreStart.UTC(),
		CoreEndUTC:     ad.CoreEnd.UTC(),
		StationElevFt:  st.Station.ElevationFt,
		FieldElevFt:    ad.Aerodrome.ElevationFt,
		IsOwnStation:   st.Category == weather.StationCategoryOwn,
		Thresholds:     thresholds,
	})
}

// markDoubtfulOwnMetar remembers an answer for the aerodrome itself whose chosen line may not be the one which holds.
func markDoubtfulOwnMetar(
	wctx *aerodromeWeatherContext,
	st weather.SelectedStation,
	sr StationReportInput,
	hasUnreadable bool,
) {
	beside := sr.Metar != nil && (len(sr.Metar.SkippedFutureLines) > 0 || len(sr.Metar.SameTime) > 0)
	if st.Category == weather.StationCategoryOwn && (hasUnreadable || beside) {
		wctx.ownMetarDoubtful = true
	}
}

// recordSkippedMetars lists the lines of a METAR answer beside the chosen one.
func recordSkippedMetars(wctx *aerodromeWeatherContext, stICAO string, m *weather.Metar, counts bool) {
	recordFutureLines(wctx, stICAO, sourceMetar, m.SkippedFutureLines)
	recordUnreadableReports(wctx, stICAO, sourceMetar, m.SkippedUnparseableLines)
	recordSameTimeMetars(wctx, stICAO, m.SameTime, counts)
}

// recordSameTimeMetars lists the further METAR lines of the issue time of the chosen one. As an unreadable line,
// they bar green only while the METAR of the station counts for the rating.
func recordSameTimeMetars(wctx *aerodromeWeatherContext, stICAO string, others []*weather.Metar, counts bool) {
	capReason := ""
	if counts {
		capReason = capReasonSameTime
	}
	recordSkippedLines(wctx, stICAO, sourceMetar, metarTexts(others), capReason, itemSameTime, conditionSameTime)
}

func metarTexts(metars []*weather.Metar) []string {
	var texts []string
	for _, m := range metars {
		texts = append(texts, m.RawText)
	}
	return texts
}

func tafTexts(tafs []*weather.Taf) []string {
	var texts []string
	for _, t := range tafs {
		texts = append(texts, t.RawText)
	}
	return texts
}

func recordRatedMetar(
	wctx *aerodromeWeatherContext,
	inputID uuid.UUID,
	st weather.SelectedStation,
	metar *weather.Metar,
	ad AerodromeEvalInput,
	staleAt time.Time,
	hasUnknown bool,
	use metarUsage,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	stICAO := st.Station.ICAO
	cat := st.Category

	evalRes, evalErr := evaluateStationMetar(st, metar, ad, thresholds)
	if evalErr != nil {
		return
	}

	hazards := append(metar.Elements.UnratedHazards(), metar.RecentHazards()...)
	for _, trend := range evalRes.OverlappingTrends {
		hazards = append(hazards, trend.Elements.UnratedHazards()...)
	}
	recordUnratedHazards(wctx, stICAO, sourceMetar, hazards)
	recordHazardClause(wctx, stICAO, sourceMetar, hazardGroups{groups: hazards})

	if metarHasWeatherUnknown(metar, evalRes.OverlappingTrends) {
		item := reasonWeatherSensorInop
		// without its station it would read as the sensor of the aerodrome
		if cat != weather.StationCategoryOwn {
			item = stICAO + " METAR without present weather"
		}
		wctx.notChecked = append(wctx.notChecked, NotCheckedItem{ID: mustUUIDv7(), Item: item, Reason: ReasonMissing})
	}

	// a station pinned for its TAF is no local observation
	if isOwnOrRefCategory(cat) && !isTafStation(st) {
		wctx.hasCurrentOwnOrRefMet = true
		if cat == weather.StationCategoryReference && wctx.metarSubstitute == "" {
			wctx.metarSubstitute = stICAO
		}
	}

	rememberAfterMetar(wctx, inputID, st, metar, ad, staleAt, use, mode, thresholds)
	wctx.ratedMetars = append(wctx.ratedMetars, preparedMetar{
		inputID:        inputID,
		selected:       st,
		metar:          metar,
		eval:           evalRes,
		staleAt:        staleAt,
		hasUnknownToks: hasUnknown,
		use:            use,
		mode:           mode,
	})
}

func metarHasWeatherUnknown(m *weather.Metar, overlappingTrends []weather.MetarTrend) bool {
	if m.Elements.WeatherUnknown {
		return true
	}
	for _, tr := range overlappingTrends {
		if tr.Elements.WeatherUnknown {
			return true
		}
	}
	return false
}

func handleMissingMetar(
	wctx *aerodromeWeatherContext,
	rec *SnapshotInput,
	st weather.SelectedStation,
	nowUTC time.Time,
) {
	avail := weather.EvaluateStationHours(st.Station, nowUTC)
	if avail.NotYetAvailable {
		rec.Status = InputStatusNotYetAvailable
		rec.ExpectedAt = avail.ExpectedAt
		wctx.inputs = append(wctx.inputs, *rec)
		recordMissingInput(wctx, st.Station.ICAO, sourceMetar, InputStatusNotYetAvailable, avail.ExpectedAt)
		return
	}
	rec.Status = InputStatusMissing
	wctx.inputs = append(wctx.inputs, *rec)
	recordMissingInput(wctx, st.Station.ICAO, sourceMetar, InputStatusMissing, nil)
}

func metarText(sr StationReportInput) string {
	if sr.Metar.RawText != "" {
		return sr.Metar.RawText
	}
	return sr.MetarRaw
}

func isIssuedInFuture(issued, nowUTC time.Time) bool {
	return issued.After(nowUTC.UTC().Add(weather.MaxIssueLead))
}

func recordFutureLines(wctx *aerodromeWeatherContext, stICAO, source string, lines []string) {
	recordSkippedLines(wctx, stICAO, source, lines, capReasonFutureReport,
		"report line with an issue time in the future", "with an issue time in the future")
}

// recordSkippedLines lists skipped reports with their text, so that a hazard in them can be read. Number and length
// are limited, because the lines come from outside and stay in the snapshot.
func recordSkippedLines(
	wctx *aerodromeWeatherContext,
	stICAO, source string,
	lines []string,
	capReason, what, condition string,
) {
	kind := strings.ToUpper(source)
	limit := maxSkippedMetarBytes
	if source == sourceTaf {
		limit = maxSkippedTafBytes
	}
	for _, line := range lines[:min(len(lines), maxListedSkippedLines)] {
		if len(line) > limit {
			// the cut may split a character, which the database rejects
			line = strings.ToValidUTF8(line[:limit], "") + "..."
		}
		recordFailedReport(wctx, stICAO, source, capReason, fmt.Sprintf("%s %s %s: %s", stICAO, kind, what, line))
	}
	if further := len(lines) - maxListedSkippedLines; further > 0 {
		noun := "lines"
		if further == 1 {
			noun = "line"
		}
		recordFailedReport(wctx, stICAO, source, capReason, fmt.Sprintf(
			"%s %s: %d further report %s %s", stICAO, kind, further, noun, condition,
		))
	}
}

// recordCarriedPartly lists a carried report of which not all is kept, which bars green.
func recordCarriedPartly(wctx *aerodromeWeatherContext, stICAO, source string) {
	recordFailedReport(wctx, stICAO, source, capReasonCarriedPartly, fmt.Sprintf(
		"%s %s (not fetched, and the earlier briefing listed a gap for this report)", stICAO, strings.ToUpper(source)))
}

// recordFailedReport lists a report which cannot be trusted. It bars green for the first reason given, and not at
// all without one.
func recordFailedReport(wctx *aerodromeWeatherContext, stationICAO, source, capReason, item string) {
	wctx.failedInputs = append(wctx.failedInputs, InputsStatusMissingItem{
		Subject: stationICAO,
		Source:  source,
		Status:  InputStatusFailed,
	})
	if wctx.failedCapReason == "" {
		wctx.failedCapReason = capReason
	}
	wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
		ID:     mustUUIDv7(),
		Item:   item,
		Reason: ReasonMissing,
	})
}

// recordSkippedTafs lists the reports of a TAF answer which did not become the forecast of the station, apart
// from those which a newer one replaces.
func recordSkippedTafs(wctx *aerodromeWeatherContext, stICAO string, taf *weather.Taf) {
	if taf == nil {
		return
	}
	recordFutureLines(wctx, stICAO, sourceTaf, taf.SkippedFutureLines)
	recordSkippedLines(wctx, stICAO, sourceTaf, taf.SkippedUndatedLines, capReasonTafDates,
		"report without an issue time, not rated", "without an issue time")
	capReason, what, condition := capReasonSameTime, itemSameTime, conditionSameTime
	if taf.IssuedAtUTC.IsZero() {
		capReason, what, condition = capReasonTafDates, "further report without an issue time", "without an issue time"
	}
	recordSkippedLines(wctx, stICAO, sourceTaf, tafTexts(taf.SameTime), capReason, what, condition)
	recordUnreadableReports(wctx, stICAO, sourceTaf, taf.SkippedUnparseableLines)
}

// recordUnreadableReports lists the reports which cannot be read. An unreadable METAR line bars green only while
// the METAR of the station counts for the rating, which processStationMetar decides.
func recordUnreadableReports(wctx *aerodromeWeatherContext, stICAO, source string, reports []string) {
	capReason := ""
	if source == sourceTaf {
		capReason = capReasonUnreadable
	}
	recordSkippedLines(wctx, stICAO, source, reports, capReason, "unreadable report", "which cannot be read")
}

// recordUnknownMetarTokens lists the groups of a METAR which cannot be read, and names them for a headline when the
// METAR counts.
func recordUnknownMetarTokens(
	wctx *aerodromeWeatherContext,
	stICAO string,
	m *weather.Metar,
	counts bool,
) bool {
	hasUnknown := false
	if len(m.UnrecognizedTokens) > 0 {
		wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
			ID: mustUUIDv7(),
			Item: fmt.Sprintf(
				"%s METAR unrecognized group (%s)",
				stICAO,
				strings.Join(m.UnrecognizedTokens, ", "),
			),
			Reason: ReasonUnknownGroup,
		})
		if counts {
			recordUnknownGroups(wctx, stICAO, sourceMetar, strings.Join(m.UnrecognizedTokens, ", "))
		}
		hasUnknown = true
	}
	return hasUnknown
}

// isRunwayShear reports whether a group is wind shear on a runway, which concerns that aerodrome only. The low-level
// wind shear of a TAF has no space.
func isRunwayShear(group string) bool {
	return strings.HasPrefix(group, "WS ")
}

// recordUnratedHazards lists the hazards of a report which counts for the flight window and which no check rates. They
// bar green.
func recordUnratedHazards(wctx *aerodromeWeatherContext, stICAO, source string, groups []string) {
	var listed []string
	for _, group := range groups {
		if !slices.Contains(listed, group) {
			listed = append(listed, group)
		}
	}
	if len(listed) == 0 {
		return
	}
	other := source == sourceMetar && stICAO != wctx.aerodrome.Aerodrome.ICAO
	if other && !slices.ContainsFunc(listed, func(group string) bool { return !isRunwayShear(group) }) {
		wctx.otherRunwayShear = true
	} else {
		wctx.hasUnratedHazards = true
	}
	item := fmt.Sprintf("%s %s: %s", stICAO, strings.ToUpper(source), strings.Join(listed, ", "))
	// reports with the same issue time can name the same hazards
	if slices.ContainsFunc(wctx.notChecked, func(n NotCheckedItem) bool { return n.Item == item }) {
		return
	}
	wctx.notChecked = append(wctx.notChecked, NotCheckedItem{ID: mustUUIDv7(), Item: item, Reason: ReasonNotRated})
}

// issueTime is the issue time of a report for its input record, nil without one.
func issueTime(issued time.Time) *time.Time {
	if issued.IsZero() {
		return nil
	}
	utc := issued.UTC()
	return &utc
}

func processStationTaf(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) []uuid.UUID {
	inputID := mustUUIDv7()
	inputIDs := []uuid.UUID{inputID}
	st := sr.Selected
	stICAO := st.Station.ICAO
	rec := newStationSnapshotInput(inputID, sourceTaf, ad.Aerodrome.ICAO, st, sr.TafFetchedAt, nowUTC)
	rec.CarriedOver = sr.TafCarried

	if recordStationFetchOrParseFailure(wctx, rec, stICAO, sourceTaf, sr.TafFetchErr, sr.TafParseErr, sr.TafRaw) {
		return inputIDs
	}
	// before the checks of the chosen report, so that the gap is listed also when that one is stale or NIL
	recordSkippedTafs(wctx, stICAO, sr.Taf)
	// the validity may start in the future, the issue time may not; also for a NIL or CNL TAF
	future := sr.Taf != nil &&
		isIssuedInFuture(sr.Taf.IssuedAtUTC, judgedAt(sr.TafCarried, sr.TafFetchedAt, nowUTC))
	if future {
		recordFailedReport(wctx, stICAO, sourceTaf, capReasonFutureReport,
			fmt.Sprintf("%s TAF issue time is in the future", stICAO))
	}
	if sr.Taf == nil || sr.Taf.IsNil || sr.Taf.IsCanceled {
		if sr.Taf != nil && recordUnknownTafTokens(wctx, stICAO, sr.Taf) {
			wctx.hasUnknownTokens = true
		}
		if sr.Taf != nil && !future {
			rec.IssuedAt = issueTime(sr.Taf.IssuedAtUTC)
		}
		handleMissingTaf(wctx, &rec, st, sr.Taf, ad, nowUTC)
		return inputIDs
	}

	raw := sr.Taf.RawText
	if raw == "" {
		raw = sr.TafRaw
	}
	validFrom := sr.Taf.ValidFromUTC.UTC()
	validTo := sr.Taf.ValidToUTC.UTC()
	rec.IssuedAt = issueTime(sr.Taf.IssuedAtUTC)
	rec.ValidFrom = &validFrom
	rec.ValidTo = &validTo
	if raw != "" {
		rec.Payload = &raw
	}
	rec.SameTime = tafTexts(sr.Taf.SameTime)

	if !nowUTC.UTC().Before(validTo) {
		rec.Status = InputStatusStale
		wctx.inputs = append(wctx.inputs, rec)
		recordMissingInput(wctx, stICAO, sourceTaf, InputStatusStale, nil)
		return inputIDs
	}

	rec.Status = InputStatusOK
	wctx.inputs = append(wctx.inputs, rec)
	listDistantTafLeftOut(wctx, st)
	if sr.TafCarriedPartly {
		recordCarriedPartly(wctx, stICAO, sourceTaf)
	}

	return rateStationTafs(wctx, inputID, sr, future, ad, nowUTC, thresholds)
}

// rateStationTafs rates the newest TAF of a station and, while that one is not valid yet, the one before it. It
// returns the inputs of both.
func rateStationTafs(
	wctx *aerodromeWeatherContext,
	inputID uuid.UUID,
	sr StationReportInput,
	future bool,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) []uuid.UUID {
	st, inputIDs := sr.Selected, []uuid.UUID{inputID}
	validFrom, validTo := sr.Taf.ValidFromUTC.UTC(), sr.Taf.ValidToUTC.UTC()
	// which of several reports with one issue time holds is unknown: the hazards of all count and none covers
	ambiguous := len(sr.Taf.SameTime) > 0
	judged := judgedAt(sr.TafCarried, sr.TafFetchedAt, nowUTC)
	newest := tafRating{untrusted: ambiguous || future, judged: judged}
	var old *weather.Taf
	// a window which starts with the newer TAF or later does not need the one before it
	if sr.Replaced != nil && validFrom.After(ad.WindowStart) {
		var oldID uuid.UUID
		old, oldID, newest.gapListed = readReplacedInput(wctx, st, sr.Replaced, ad, nowUTC)
		inputIDs = append(inputIDs, oldID)
	}
	if old != nil {
		oldAt := judgedAt(sr.Replaced.Carried, sr.Replaced.FetchedAt, nowUTC)
		newest.together = !newest.untrusted &&
			coverAsPair(old, sr.Taf, wctx.coverStart, ad.WindowEnd, oldAt, judged)
		newest.joined = !newest.untrusted &&
			coverAsPair(old, sr.Taf, wctx.coverStart, earliest(ad.WindowEnd, validTo), oldAt, judged)
	}
	for _, taf := range append([]*weather.Taf{sr.Taf}, sr.Taf.SameTime...) {
		if nowUTC.UTC().Before(taf.ValidToUTC) {
			rateStationTaf(wctx, inputID, st, taf, newest, ad, nowUTC, thresholds)
		}
	}
	if old == nil {
		return inputIDs
	}
	oldAt := judgedAt(sr.Replaced.Carried, sr.Replaced.FetchedAt, nowUTC)
	before := tafRating{
		untrusted: len(old.SameTime) > 0 || isIssuedInFuture(old.IssuedAtUTC, oldAt),
		judged:    oldAt,
		together:  newest.together, replaced: true,
		// the newer one rates the rest, so a finding does not end at the handover
		staleAt: validTo,
	}
	// a newer one which cannot be trusted replaces nothing, so the old one rates in full
	trusted := !newest.untrusted && sr.Taf.DateProblem(judged) == ""
	for _, taf := range append([]*weather.Taf{old}, old.SameTime...) {
		rating, rated := before, taf
		if trusted {
			rated = cutTaf(taf, validFrom)
		}
		// else, and when it ends before the newer one starts, its own end counts
		if !trusted || taf.ValidToUTC.Before(validFrom) {
			rating.staleAt = time.Time{}
		}
		rateStationTaf(wctx, inputIDs[1], st, rated, rating, ad, nowUTC, thresholds)
	}
	return inputIDs
}

// tafRating says how one forecast of a station takes part in the rating.
type tafRating struct {
	// untrusted keeps the hazards of the TAF, but lets it cover nothing
	untrusted bool
	// replaced is set for the TAF valid now beside a newer one, and together when both cover the window
	replaced, together bool
	// joined is set when both cover from now until the newer one ends
	joined bool
	// gapListed is set when the TAF before this one is listed as missing
	gapListed bool
	// staleAt ends a finding of the TAF, zero for the end of its validity
	staleAt time.Time
	// judged is the time at which the dates of the TAF are judged, see judgedAt
	judged time.Time
}

// rateStationTaf rates one forecast of a station.
func rateStationTaf(
	wctx *aerodromeWeatherContext,
	inputID uuid.UUID,
	st weather.SelectedStation,
	taf *weather.Taf,
	rating tafRating,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) {
	stICAO := st.Station.ICAO
	validFrom := taf.ValidFromUTC.UTC()
	validTo := taf.ValidToUTC.UTC()

	// recorded first, as a TAF with bad dates is listed as failed also when it is untrusted for another reason
	untrusted := recordTafDateProblem(wctx, stICAO, taf, rating.judged) || rating.untrusted
	hasUnknown := recordUnknownTafTokens(wctx, stICAO, taf) || untrusted
	inValidity := weather.IntervalsOverlap(validFrom, validTo, ad.WindowStart.UTC(), ad.WindowEnd.UTC())
	covers := rating.together ||
		!validFrom.After(wctx.coverStart) && !validTo.Before(ad.WindowEnd.UTC()) && inValidity
	switch {
	case untrusted:
		wctx.hasUncoveredTaf = wctx.hasUncoveredTaf || !inValidity
	// the newer TAF lists what both leave uncovered
	case !covers && !rating.replaced && !rating.gapListed:
		recordUncoveredTaf(wctx, st, taf, rating.joined, ad, inValidity, nowUTC)
	}
	// such a group can hold any hazard, also in a TAF which misses the window
	if hasUnknown {
		wctx.hasUnknownTokens = true
	}
	// also a TAF which misses the window can hold a condition shortly after it
	staleAt := cmp.Or(rating.staleAt, validTo)
	rememberAfterTaf(wctx, inputID, st, taf, staleAt, ad, thresholds)
	if !inValidity && !taf.HasOutOfValidityGroup {
		return
	}

	// a TAF which covers from now on is rated over its own part of the window
	start, end := ad.WindowStart.UTC(), ad.WindowEnd.UTC()
	if covers && inValidity {
		start, end = latest(start, validFrom), earliest(end, validTo)
	}
	evalRes, evalErr := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  ad.TargetTime.UTC(),
		WindowStartUTC: start,
		WindowEndUTC:   end,
		CoreStartUTC:   ad.CoreStart.UTC(),
		CoreEndUTC:     ad.CoreEnd.UTC(),
		StationElevFt:  st.Station.ElevationFt,
		FieldElevFt:    ad.Aerodrome.ElevationFt,
		IsOwnStation:   st.Category == weather.StationCategoryOwn,
		Thresholds:     thresholds,
	})
	if evalErr != nil {
		return
	}
	if !inValidity && len(evalRes.PrevailingSegments) == 0 && len(evalRes.OverlappingChangeGroups) == 0 {
		return
	}

	var hazards []string
	for _, hazard := range tafHazards(evalRes) {
		recordHazardClause(wctx, stICAO, sourceTaf, hazard)
		hazards = append(hazards, hazard.groups...)
	}
	recordUnratedHazards(wctx, stICAO, sourceTaf, hazards)

	wctx.overlappingTafs = append(wctx.overlappingTafs, preparedTaf{
		inputID:        inputID,
		selected:       st,
		taf:            taf,
		eval:           evalRes,
		staleAt:        staleAt,
		hasUnknownToks: hasUnknown,
		coversWindow:   inValidity && !evalRes.OutsideValidity && !untrusted,
		distantCovers:  distantPinCovers(wctx, st),
	})
}

// recordTafDateProblem lists a TAF whose dates cannot be trusted, and reports whether it did. An issue time in the
// future is listed before.
func recordTafDateProblem(wctx *aerodromeWeatherContext, stICAO string, taf *weather.Taf, nowUTC time.Time) bool {
	problem := taf.DateProblem(nowUTC)
	if problem == "" || isIssuedInFuture(taf.IssuedAtUTC, nowUTC) {
		return false
	}
	recordFailedReport(wctx, stICAO, sourceTaf, capReasonTafDates, fmt.Sprintf("%s TAF %s", stICAO, problem))
	return true
}

// recordUncoveredTaf records a TAF which does not cover the whole window. Without any overlap and with its next issue
// ahead, it is listed right away; else it waits until the coverage by the other TAFs is known.
func recordUncoveredTaf(
	wctx *aerodromeWeatherContext,
	st weather.SelectedStation,
	taf *weather.Taf,
	joined bool,
	ad AerodromeEvalInput,
	inValidity bool,
	nowUTC time.Time,
) {
	wctx.hasUncoveredTaf = true
	uncovered := uncoveredTaf{stationICAO: st.Station.ICAO}
	ahead, expected := expectedTaf(st.Station, taf, joined, ad.WindowStart, ad.WindowEnd, nowUTC, wctx.tafDelay)
	if ahead {
		if !inValidity {
			recordMissingInput(wctx, st.Station.ICAO, sourceTaf, InputStatusNotYetAvailable, expected)
			return
		}
		uncovered.ahead, uncovered.expectedAt = true, expected
	}
	wctx.uncoveredTafs = append(wctx.uncoveredTafs, uncovered)
}

func recordUnknownTafTokens(wctx *aerodromeWeatherContext, stICAO string, taf *weather.Taf) bool {
	if len(taf.UnrecognizedTokens) == 0 && !taf.HasCorruptGroup && !taf.HasOutOfValidityGroup {
		return false
	}
	detail := strings.Join(taf.UnrecognizedTokens, ", ")
	if detail == "" {
		if taf.HasOutOfValidityGroup {
			detail = "out-of-validity change group"
		} else {
			detail = "corrupt change group"
		}
	}
	wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
		ID:     mustUUIDv7(),
		Item:   fmt.Sprintf("%s TAF unrecognized group (%s)", stICAO, detail),
		Reason: ReasonUnknownGroup,
	})
	recordUnknownGroups(wctx, stICAO, sourceTaf, detail)
	return true
}

func handleMissingTaf(
	wctx *aerodromeWeatherContext,
	rec *SnapshotInput,
	st weather.SelectedStation,
	taf *weather.Taf,
	ad AerodromeEvalInput,
	nowUTC time.Time,
) {
	avail := weather.EvaluateStationHours(st.Station, nowUTC)
	if avail.NotYetAvailable {
		rec.Status = InputStatusNotYetAvailable
		rec.ExpectedAt = avail.ExpectedAt
		wctx.inputs = append(wctx.inputs, *rec)
		recordMissingInput(wctx, st.Station.ICAO, sourceTaf, InputStatusNotYetAvailable, avail.ExpectedAt)
		return
	}
	dated := datedTaf(taf, nowUTC)
	if ahead, expected := expectedTaf(
		st.Station,
		dated,
		false,
		ad.WindowStart,
		ad.WindowEnd,
		nowUTC,
		wctx.tafDelay,
	); ahead {
		rec.Status = InputStatusNotYetAvailable
		rec.ExpectedAt = expected
		wctx.inputs = append(wctx.inputs, *rec)
		recordMissingInput(wctx, st.Station.ICAO, sourceTaf, InputStatusNotYetAvailable, expected)
		return
	}
	rec.Status = InputStatusMissing
	wctx.inputs = append(wctx.inputs, *rec)
	recordMissingInput(wctx, st.Station.ICAO, sourceTaf, InputStatusMissing, nil)
}

// datedTaf is the TAF as the issue of its time, nil when its dates cannot be trusted.
func datedTaf(taf *weather.Taf, nowUTC time.Time) *weather.Taf {
	if taf == nil || isIssuedInFuture(taf.IssuedAtUTC, nowUTC) || taf.DateProblem(nowUTC) != "" {
		return nil
	}
	return taf
}

// expectedTaf reports whether a regular TAF which serves the flight window is still ahead, and its issue time: the
// first one which starts no later than the time covered so far and ends no earlier than the window. Without listed
// issue times no time is named, and routine TAFs below 12 h of validity count as issued every 3 h, longer ones every
// 6 h (ICAO Annex 3). A newest TAF which is joined with the one it replaces covers until its end before it starts.
func expectedTaf(
	st weather.Station,
	newest *weather.Taf,
	joined bool,
	windowStart, windowEnd, nowUTC time.Time,
	delay time.Duration,
) (bool, *time.Time) {
	if st.TafValidityH == nil || *st.TafValidityH <= 0 {
		return windowEnd.UTC().Add(-defaultTafLeadHorizon).After(nowUTC), nil
	}
	validity := time.Duration(*st.TafValidityH) * time.Hour
	if !st.HasTafIssueTimes(nowUTC) {
		cycle := longTafCycle
		if validity < longTafValidity {
			cycle = shortTafCycle
		}
		start := windowEnd.UTC().Add(-validity + cycle - time.Nanosecond).Truncate(cycle)
		return start.After(nowUTC), nil
	}
	covered := coverageStart(windowStart.UTC(), windowEnd.UTC(), nowUTC.UTC())
	// without a current TAF after the window has started, the next one covers from its own start
	latestStart := covered
	switch {
	// a canceled or NIL TAF forecasts nothing
	case newest != nil && !newest.IsNil && !newest.IsCanceled && (joined || !newest.ValidFromUTC.After(covered)) && newest.ValidToUTC.After(covered):
		covered = newest.ValidToUTC.UTC()
		latestStart = covered
	case covered.After(windowStart):
		latestStart = windowEnd.UTC().Add(-time.Nanosecond)
	}
	// a listed issue stays the expected one until its forecast is due
	due := nowUTC.UTC().Add(-delay)
	issue, ok := st.NextTafIssue(due, latestStart, newest, delay, func(issue time.Time) bool {
		from := weather.TafValidityStart(issue)
		return !from.After(latestStart) && !from.Add(validity).Before(windowEnd)
	})
	if !ok {
		return false, nil
	}
	return true, &issue
}

func finalizeWeatherContext(wctx *aerodromeWeatherContext) {
	resolveCoveringTaf(wctx)
	recordUncoveredTafs(wctx)
	recordFailedInputs(wctx)
	summarizeWeatherSources(wctx)
	applyTafSubstituteLabel(wctx)

	switch {
	case wctx.distantOnly:
		wctx.weatherGapCapReason = "only distant proxy station available"
		if slices.ContainsFunc(wctx.aerodrome.Stations, func(sr StationReportInput) bool {
			return isDistantPin(sr.Selected)
		}) {
			wctx.weatherGapCapReason = "only distant pin station available"
		}
	case wctx.failedCapReason != "":
		wctx.weatherGapCapReason = wctx.failedCapReason
	case wctx.replacedCapReason != "":
		wctx.weatherGapCapReason = wctx.replacedCapReason
	case wctx.hasUnratedHazards:
		wctx.weatherGapCapReason = capReasonHazard
	case wctx.hasUnknownTokens:
		wctx.weatherGapCapReason = capReasonUnknownGroup
	case wctx.requiresCurrentMetar && !wctx.hasCurrentOwnOrRefMet:
		wctx.weatherGapCapReason = "no current own or reference METAR available"
	case !wctx.hasCoveringTaf:
		wctx.weatherGapCapReason = capReasonNoCoveringTaf
	}
}

// recordUncoveredTafs lists the TAFs which do not cover the flight window. When an own or reference TAF does,
// only the one of the aerodrome itself is listed, which then names its substitute.
func recordUncoveredTafs(wctx *aerodromeWeatherContext) {
	const windowLayout = "021504Z"
	for _, u := range wctx.uncoveredTafs {
		if wctx.hasCoveringTaf && u.stationICAO != wctx.aerodrome.Aerodrome.ICAO {
			continue
		}
		status, reason := InputStatusMissing, ReasonMissing
		if u.ahead {
			status, reason = InputStatusNotYetAvailable, ReasonNotYetAvailable
		}
		wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
			Subject:    u.stationICAO,
			Source:     sourceTaf,
			Status:     status,
			ExpectedAt: u.expectedAt,
		})
		wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
			ID: mustUUIDv7(),
			Item: fmt.Sprintf(
				"%s TAF does not cover the flight window %s to %s",
				u.stationICAO,
				wctx.aerodrome.WindowStart.UTC().Format(windowLayout),
				wctx.aerodrome.WindowEnd.UTC().Format(windowLayout),
			),
			Reason:     reason,
			ResolvesAt: u.expectedAt,
		})
	}
}

// recordFailedInputs adds a missing input for each untrusted report, so that the summary does not call all inputs
// current, unless its station and source are listed already.
func recordFailedInputs(wctx *aerodromeWeatherContext) {
	for _, failed := range wctx.failedInputs {
		listed := slices.ContainsFunc(wctx.missingItems, func(m InputsStatusMissingItem) bool {
			return m.Subject == failed.Subject && m.Source == failed.Source
		})
		if !listed {
			wctx.missingItems = append(wctx.missingItems, failed)
		}
	}
}

func resolveCoveringTaf(wctx *aerodromeWeatherContext) {
	for _, pt := range wctx.overlappingTafs {
		if pt.coversWindow && pt.selected.Category == weather.StationCategoryOwn {
			wctx.hasCoveringTaf = true
			wctx.tafSubstitute = ""
			return
		}
	}
	if substitute := substituteTaf(wctx); substitute != "" {
		wctx.hasCoveringTaf = true
		wctx.tafSubstitute = substitute
	}
}

// substituteTaf names the station whose TAF covers the window for the aerodrome: the nearest reference station, then
// a distant pin. It is empty without one.
func substituteTaf(wctx *aerodromeWeatherContext) string {
	for _, pt := range wctx.overlappingTafs {
		if pt.coversWindow && pt.selected.Category == weather.StationCategoryReference {
			return pt.selected.Station.ICAO
		}
	}
	for _, pt := range wctx.overlappingTafs {
		if pt.coversWindow && pt.distantCovers {
			return pt.selected.Station.ICAO
		}
	}
	return ""
}

func summarizeWeatherSources(wctx *aerodromeWeatherContext) {
	usableCount := 0
	allDistant := true
	for _, pm := range wctx.ratedMetars {
		usableCount++
		if isTafStation(pm.selected) {
			continue
		}
		if !isDistantCategory(pm.selected.Category) {
			allDistant = false
		}
		// those of another station bar green per check
		if pm.hasUnknownToks && pm.selected.Category == weather.StationCategoryOwn {
			wctx.hasUnknownTokens = true
		}
	}
	for _, pt := range wctx.overlappingTafs {
		usableCount++
		if !isDistantCategory(pt.selected.Category) || pt.distantCovers {
			allDistant = false
		}
		if pt.hasUnknownToks && pt.selected.Category == weather.StationCategoryOwn {
			wctx.hasUnknownTokens = true
		}
	}
	wctx.hasUsableWeather = usableCount > 0
	wctx.distantOnly = usableCount > 0 && allDistant
}

func applyTafSubstituteLabel(wctx *aerodromeWeatherContext) {
	if !wctx.hasCoveringTaf || wctx.tafSubstitute == "" {
		return
	}
	subText := buildSubstituteSummary(wctx)
	for i := range wctx.missingItems {
		item := wctx.missingItems[i]
		if item.Subject == wctx.aerodrome.Aerodrome.ICAO && item.Source == sourceTaf {
			wctx.missingItems[i].Substitute = &subText
		}
	}
}

func buildSubstituteSummary(wctx *aerodromeWeatherContext) string {
	for _, pt := range wctx.overlappingTafs {
		if pt.selected.Station.ICAO == wctx.tafSubstitute {
			return fmt.Sprintf(
				"%s TAF (%.1f NM %s, %+d ft)",
				pt.selected.Station.ICAO,
				pt.selected.DistanceNM,
				compassDirection(pt.selected.BearingDeg),
				pt.selected.ElevDiffFt,
			)
		}
	}
	return wctx.tafSubstitute + " TAF"
}

func evaluateNonWindWeatherChecks(
	wctx *aerodromeWeatherContext,
	in EvalInput,
	seedInvalid bool,
	seedCapReason string,
) ([]Finding, []NotCheckedItem) {
	icao := wctx.aerodrome.Aerodrome.ICAO
	if !wctx.hasUsableWeather {
		return buildOutageNonWindFindings(icao, wctx.inputs, outageReason(wctx)), nil
	}

	ceil := evaluateCeilingCheck(wctx, in, seedInvalid, seedCapReason)
	vis := evaluateVisibilityCheck(wctx, in)
	ts := evaluateThunderstormCheck(wctx)
	fz := evaluateFreezingPrecipCheck(wctx)

	findings := []Finding{ceil, vis, ts, fz}
	extraNotChecked := make([]NotCheckedItem, 0)

	dpFinding, dpNotChecked := evaluateDewpointCheck(wctx, in)
	if dpFinding != nil {
		findings = append(findings, *dpFinding)
	}
	if dpNotChecked != nil {
		extraNotChecked = append(extraNotChecked, *dpNotChecked)
	}
	return findings, extraNotChecked
}

func outageReason(wctx *aerodromeWeatherContext) string {
	icao := wctx.aerodrome.Aerodrome.ICAO
	if wctx.hasUncoveredTaf {
		if awaited, ok := wctx.awaitedTaf(); ok {
			return awaited
		}
		return fmt.Sprintf("Weather at %s unavailable: no TAF which was read covers the flight window", icao)
	}
	return fmt.Sprintf("Weather at %s unavailable: no own, reference, or fallback station data available", icao)
}

func buildOutageNonWindFindings(icao string, inputs []SnapshotInput, reason string) []Finding {
	ids := collectInputIDsForSubject(inputs, icao)
	codes := []string{
		rules.CheckCeiling,
		rules.CheckVisibility,
		rules.CheckDewpointSpread,
		rules.CheckThunderstorm,
		rules.CheckFreezingPrecip,
	}
	out := make([]Finding, 0, len(codes))
	for _, code := range codes {
		c := code
		r := RatingUnknown
		vals := map[string]any{"station_status": InputStatusMissing}
		if code == rules.CheckCeiling {
			vals[valKeyCeilingState] = CeilingStateUnavailable
		}
		out = append(out, Finding{
			ID:        mustUUIDv7(),
			Kind:      KindCheck,
			CheckCode: &c,
			Subject:   icao,
			Rating:    &r,
			Reason:    reason,
			Values:    vals,
			InputIDs:  ids,
		})
	}
	return out
}

func evaluateCeilingCheck(
	wctx *aerodromeWeatherContext,
	in EvalInput,
	seedInvalid bool,
	seedCapReason string,
) Finding {
	icao := wctx.aerodrome.Aerodrome.ICAO
	personalMin := in.Minima.Data.CeilingAALGreenMinFt
	ceilingRedFt := in.Rules.CeilingLegalRedFt()
	var merged *mergedWeatherCheck

	for _, pm := range wctx.ratedMetars {
		cand := rateMetarCeiling(pm)
		cand.limitTo(wctx, pm, rules.CheckCeiling)
		merged = mergeWeatherCandidate(merged, cand)
	}
	for _, pt := range wctx.overlappingTafs {
		if cand := rateTafCeiling(pt, wctx.hasCoveringTaf); tafCounts(wctx, pt, rules.CheckCeiling, cand.rating) {
			merged = mergeWeatherCandidate(merged, cand)
		}
	}

	if merged == nil {
		f := unknownCheckFinding(rules.CheckCeiling, icao, "Ceiling unavailable")
		f.Values[valKeyCeilingState] = CeilingStateUnavailable
		return f
	}

	merged = mergeAfterWindow(
		merged,
		wctx,
		rules.CheckCeiling,
		rateMetarCeiling,
		func(pt preparedTaf) mergedWeatherCheck {
			return rateTafCeiling(pt, wctx.hasCoveringTaf)
		},
	)
	applyWeatherGapCap(merged, wctx, rules.CheckCeiling)
	// the elevation of another station comes from the reference data
	if merged.stationCategory != weather.StationCategoryOwn {
		merged.staleAt = minTimePtr(merged.staleAt, seedValidityEndTimestamp(in.Seed.ValidTo))
	}
	if merged.rating == RatingGreen && seedInvalid && merged.stationCategory != weather.StationCategoryOwn {
		sub := SubTypeIncomplete
		merged.rating = RatingPurple
		merged.subType = &sub
		if seedCapReason != "" {
			merged.capReason = seedCapReason
		} else {
			merged.capReason = reasonSeedOutsideValidity
		}
	}
	reason := formatCeilingReason(icao, merged, personalMin, ceilingRedFt, wctx)
	vals := map[string]any{
		valKeyCeilingState:    resolveCeilingState(merged),
		"personal_limit_ft":   personalMin,
		"red_limit_ft":        ceilingRedFt,
		valKeyStationICAO:     merged.stationICAO,
		valKeyStationCategory: merged.stationCategory,
		valKeyElevDiffFt:      merged.elevDiffFt,
		"source_label":        formatSourceLabel(merged.stationICAO, merged.sourceKind),
	}
	if merged.adjustedCeilFt != nil {
		vals["ceiling_at_field_ft"] = *merged.adjustedCeilFt
		vals["ceiling_display_ft"] = max(0, *merged.adjustedCeilFt)
	}
	if merged.rawBaseFt != nil {
		vals["base_at_station_ft"] = *merged.rawBaseFt
	}
	if merged.cloudLabel != "" {
		vals["cloud_label"] = merged.cloudLabel
	}
	if merged.tafTrendLabel != "" {
		vals["taf_trend_label"] = merged.tafTrendLabel
		vals["taf_trend_rating"] = merged.tafTrendRating
	}

	code := rules.CheckCeiling
	rating := merged.rating
	return Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &code,
		Subject:   icao,
		Rating:    &rating,
		SubType:   merged.subType,
		Basis:     merged.basis,
		Reason:    reason,
		Values:    vals,
		StaleAt:   merged.staleAt,
		InputIDs:  dedupUUIDs(merged.inputIDs),
	}
}

func rateMetarCeiling(pm preparedMetar) mergedWeatherCheck {
	cr := pm.eval.Ceiling
	stale := pm.staleAt
	cand := mergedWeatherCheck{
		unreadable:        cr.UnreadableGroup,
		rating:            cr.Rating,
		callout:           cr.Callout,
		stationICAO:       pm.selected.Station.ICAO,
		stationCategory:   pm.selected.Category,
		sourceKind:        sourceMetar,
		elevDiffFt:        pm.selected.ElevDiffFt,
		rawBaseFt:         cr.RawBaseAtStationFt,
		adjustedCeilFt:    cr.AdjustedCeilingFt,
		ceilingUnknown:    cr.CeilingUnknown,
		cloudLabel:        describeMetarCeilingLabel(pm.metar.Elements, pm.eval, cr),
		inputIDs:          []uuid.UUID{pm.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: isOwnOrRefCategory(pm.selected.Category),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	return cand
}

func describeMetarCeilingLabel(baseEl weather.Elements, eval weather.MetarEvalResult, cr weather.CheckRating) string {
	if cr.RawBaseAtStationFt != nil {
		rawBaseFt := *cr.RawBaseAtStationFt
		if lbl := matchCeilingLabel(baseEl, rawBaseFt); lbl != "" {
			return lbl
		}
		for _, tr := range eval.OverlappingTrends {
			if lbl := matchCeilingLabel(tr.Elements, rawBaseFt); lbl != "" {
				return lbl
			}
		}
		return fmt.Sprintf("BKN%03d", rawBaseFt/cloudBaseDivisor)
	}
	if cr.Rating == RatingPurple || cr.Rating == RatingUnknown {
		if lbl := describeUnknownCeilingLabel(baseEl); lbl != "" {
			return lbl
		}
		for _, tr := range eval.OverlappingTrends {
			if lbl := describeUnknownCeilingLabel(tr.Elements); lbl != "" {
				return lbl
			}
		}
		return ""
	}
	return describeSkyLabel(baseEl)
}

func rateTafCeiling(pt preparedTaf, hasCoveringTaf bool) mergedWeatherCheck {
	cr := effectiveTafCheckRating(pt, pt.eval.Ceiling, hasCoveringTaf)
	stale := pt.staleAt
	cand := mergedWeatherCheck{
		unreadable:        cr.UnreadableGroup,
		period:            cr.Period,
		rating:            cr.Rating,
		callout:           cr.Callout,
		stationICAO:       pt.selected.Station.ICAO,
		stationCategory:   pt.selected.Category,
		sourceKind:        sourceTaf,
		elevDiffFt:        pt.selected.ElevDiffFt,
		rawBaseFt:         cr.RawBaseAtStationFt,
		adjustedCeilFt:    cr.AdjustedCeilingFt,
		ceilingUnknown:    cr.CeilingUnknown,
		cloudLabel:        describeTafCeilingLabel(pt.eval, cr),
		inputIDs:          []uuid.UUID{pt.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: forecastsNearby(pt),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	if cr.Callout != "" && cr.AdjustedCeilingFt != nil {
		cand.tafTrendLabel = fmt.Sprintf("%s %s", cr.Callout, formatFeet(max(0, *cr.AdjustedCeilingFt)))
		cand.tafTrendRating = cr.Rating
	}
	return cand
}

func evaluateVisibilityCheck(wctx *aerodromeWeatherContext, in EvalInput) Finding {
	icao := wctx.aerodrome.Aerodrome.ICAO
	personalMinKm := in.Minima.Data.VisibilityGreenMinKm
	visRedM := in.Rules.VisibilityLegalRedM()
	visRedKm := float64(visRedM) / metersPerKilometer
	var merged *mergedWeatherCheck

	for _, pm := range wctx.ratedMetars {
		cand := rateMetarVisibility(pm)
		cand.limitTo(wctx, pm, rules.CheckVisibility)
		merged = mergeWeatherCandidate(merged, cand)
	}
	for _, pt := range wctx.overlappingTafs {
		if cand := rateTafVisibility(pt, wctx.hasCoveringTaf); tafCounts(wctx, pt, rules.CheckVisibility, cand.rating) {
			merged = mergeWeatherCandidate(merged, cand)
		}
	}

	if merged == nil {
		return unknownCheckFinding(rules.CheckVisibility, icao, "Visibility unavailable")
	}

	merged = mergeAfterWindow(
		merged,
		wctx,
		rules.CheckVisibility,
		rateMetarVisibility,
		func(pt preparedTaf) mergedWeatherCheck {
			return rateTafVisibility(pt, wctx.hasCoveringTaf)
		},
	)
	applyWeatherGapCap(merged, wctx, rules.CheckVisibility)
	vals := map[string]any{
		valKeyUnit:            rules.UnitKilometers,
		"personal_limit_km":   personalMinKm,
		"red_limit_km":        visRedKm,
		valKeyStationICAO:     merged.stationICAO,
		valKeyStationCategory: merged.stationCategory,
	}
	const visTenKmM = 10000
	if merged.visM != nil {
		visKm := float64(*merged.visM) / metersPerKilometer
		vals["visibility_m"] = *merged.visM
		vals[valKeyRawValue] = visKm
		if *merged.visM >= visTenKmM {
			vals[valKeyDisplayValue] = ">= 10"
		} else {
			vals[valKeyDisplayValue] = fmt.Sprintf("%.1f", visKm)
		}
	}

	code := rules.CheckVisibility
	rating := merged.rating
	return Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &code,
		Subject:   icao,
		Rating:    &rating,
		SubType:   merged.subType,
		Basis:     merged.basis,
		Reason:    formatVisibilityReason(icao, merged, personalMinKm, visRedKm, wctx),
		Values:    vals,
		StaleAt:   merged.staleAt,
		InputIDs:  dedupUUIDs(merged.inputIDs),
	}
}

func rateMetarVisibility(pm preparedMetar) mergedWeatherCheck {
	cr := pm.eval.Visibility
	stale := pm.staleAt
	visM := cr.VisibilityM
	if visM == nil && cr.Rating == RatingGreen && pm.metar.Elements.CAVOK {
		const visTenKmM = 10000
		vis := visTenKmM
		visM = &vis
	}
	cand := mergedWeatherCheck{
		unreadable:        cr.UnreadableGroup,
		rating:            cr.Rating,
		callout:           cr.Callout,
		stationICAO:       pm.selected.Station.ICAO,
		stationCategory:   pm.selected.Category,
		sourceKind:        sourceMetar,
		visM:              visM,
		inputIDs:          []uuid.UUID{pm.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: isOwnOrRefCategory(pm.selected.Category),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	return cand
}

func rateTafVisibility(pt preparedTaf, hasCoveringTaf bool) mergedWeatherCheck {
	cr := effectiveTafCheckRating(pt, pt.eval.Visibility, hasCoveringTaf)
	stale := pt.staleAt
	cand := mergedWeatherCheck{
		unreadable:        cr.UnreadableGroup,
		period:            cr.Period,
		rating:            cr.Rating,
		callout:           cr.Callout,
		stationICAO:       pt.selected.Station.ICAO,
		stationCategory:   pt.selected.Category,
		sourceKind:        sourceTaf,
		visM:              cr.VisibilityM,
		inputIDs:          []uuid.UUID{pt.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: forecastsNearby(pt),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	return cand
}

func effectiveTafCheckRating(pt preparedTaf, cr weather.CheckRating, hasCoveringTaf bool) weather.CheckRating {
	if hasCoveringTaf && !pt.coversWindow && !pt.hasUnknownToks && cr.OutsideValidityCapped {
		cr.Rating = RatingGreen
		cr.SubType = ""
		cr.Basis = BasisPersonal
		cr.OutsideValidityCapped = false
	}
	return cr
}

func applyTafCheckSubTypeAndBasis(cand *mergedWeatherCheck, cr weather.CheckRating) {
	if cr.SubType != "" {
		sub := cr.SubType
		cand.subType = &sub
	} else if cr.Rating == RatingPurple {
		sub := SubTypeIncomplete
		cand.subType = &sub
	}
	if cr.Basis != "" {
		b := cr.Basis
		cand.basis = &b
	}
}

func evaluateHazardCheck(
	wctx *aerodromeWeatherContext,
	checkCode string,
	hazardLabel string,
	unavailableReason string,
	rateMetar func(preparedMetar) mergedWeatherCheck,
	selectTaf func(weather.TafEvalResult) weather.CheckRating,
) Finding {
	icao := wctx.aerodrome.Aerodrome.ICAO
	var merged *mergedWeatherCheck

	for _, pm := range wctx.ratedMetars {
		cand := rateMetar(pm)
		cand.limitTo(wctx, pm, checkCode)
		merged = mergeWeatherCandidate(merged, cand)
	}
	for _, pt := range wctx.overlappingTafs {
		cand := rateTafCategorical(pt, effectiveTafCheckRating(pt, selectTaf(pt.eval), wctx.hasCoveringTaf))
		if tafCounts(wctx, pt, checkCode, cand.rating) {
			merged = mergeWeatherCandidate(merged, cand)
		}
	}

	if merged == nil {
		return unknownCheckFinding(checkCode, icao, unavailableReason)
	}
	merged = mergeAfterWindow(merged, wctx, checkCode, rateMetar, func(pt preparedTaf) mergedWeatherCheck {
		return rateTafCategorical(pt, selectTaf(pt.eval))
	})
	applyWeatherGapCap(merged, wctx, checkCode)

	code := checkCode
	rating := merged.rating
	return Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &code,
		Subject:   icao,
		Rating:    &rating,
		SubType:   merged.subType,
		Basis:     merged.basis,
		Reason:    formatHazardReason(checkCode, hazardLabel, icao, merged, wctx),
		Values: map[string]any{
			valKeyStationICAO:     merged.stationICAO,
			valKeyStationCategory: merged.stationCategory,
			"callout":             merged.callout,
		},
		StaleAt:  merged.staleAt,
		InputIDs: dedupUUIDs(merged.inputIDs),
	}
}

func evaluateThunderstormCheck(wctx *aerodromeWeatherContext) Finding {
	return evaluateHazardCheck(
		wctx,
		rules.CheckThunderstorm,
		"Thunderstorm/CB",
		"Thunderstorm status unavailable",
		rateMetarThunderstorm,
		func(ev weather.TafEvalResult) weather.CheckRating { return ev.Thunderstorm },
	)
}

func rateMetarThunderstorm(pm preparedMetar) mergedWeatherCheck {
	cr := pm.eval.Thunderstorm
	stale := pm.staleAt
	callout := cr.Callout
	if callout == "" && cr.Rating == RatingAmber && metarHasVCTS(pm) {
		callout = "VCTS"
	}
	cand := mergedWeatherCheck{
		rating:            cr.Rating,
		callout:           callout,
		stationICAO:       pm.selected.Station.ICAO,
		stationCategory:   pm.selected.Category,
		sourceKind:        sourceMetar,
		inputIDs:          []uuid.UUID{pm.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: isOwnOrRefCategory(pm.selected.Category),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	return cand
}

func metarHasVCTS(pm preparedMetar) bool {
	if pm.metar.Elements.HasVCTS {
		return true
	}
	for _, tr := range pm.eval.OverlappingTrends {
		if tr.Elements.HasVCTS {
			return true
		}
	}
	return false
}

func evaluateFreezingPrecipCheck(wctx *aerodromeWeatherContext) Finding {
	return evaluateHazardCheck(
		wctx,
		rules.CheckFreezingPrecip,
		"Freezing precipitation",
		"Freezing precipitation status unavailable",
		rateMetarFreezingPrecip,
		func(ev weather.TafEvalResult) weather.CheckRating { return ev.FreezingPrecip },
	)
}

func rateMetarFreezingPrecip(pm preparedMetar) mergedWeatherCheck {
	cr := pm.eval.FreezingPrecip
	stale := pm.staleAt
	cand := mergedWeatherCheck{
		rating:            cr.Rating,
		callout:           cr.Callout,
		stationICAO:       pm.selected.Station.ICAO,
		stationCategory:   pm.selected.Category,
		sourceKind:        sourceMetar,
		inputIDs:          []uuid.UUID{pm.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: isOwnOrRefCategory(pm.selected.Category),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	return cand
}

func rateTafCategorical(pt preparedTaf, cr weather.CheckRating) mergedWeatherCheck {
	stale := pt.staleAt
	cand := mergedWeatherCheck{
		period:            cr.Period,
		rating:            cr.Rating,
		callout:           cr.Callout,
		stationICAO:       pt.selected.Station.ICAO,
		stationCategory:   pt.selected.Category,
		sourceKind:        sourceTaf,
		inputIDs:          []uuid.UUID{pt.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: forecastsNearby(pt),
	}
	applyTafCheckSubTypeAndBasis(&cand, cr)
	return cand
}

// dewpointReports are the dewpoint spread of the METARs and, of those which rate it, what a finding without any
// spread names.
type dewpointReports struct {
	merged     *mergedWeatherCheck
	rates      bool
	listedOnly bool
	ids        []uuid.UUID
	staleAt    *time.Time
	station    string
	category   string
}

func collectDewpoint(wctx *aerodromeWeatherContext, minSpread float64) dewpointReports {
	var out dewpointReports
	for _, pm := range wctx.ratedMetars {
		use := metarUse(wctx, pm, rules.CheckDewpointSpread)
		if use == metarNote {
			continue
		}
		// a METAR which may only worsen lacks nothing for the aerodrome
		if use == metarRates {
			out.rates = true
			// an unrecognized group may be the temperature group, which then is not just missing
			out.listedOnly = out.listedOnly ||
				isLocal(pm.selected) && pm.mode == metarModePrimary && !pm.hasUnknownToks
		}
		if pm.metar.SpreadC != nil {
			cand := rateMetarDewpoint(pm, minSpread)
			cand.limitTo(wctx, pm, rules.CheckDewpointSpread)
			out.merged = mergeWeatherCandidate(out.merged, cand)
			continue
		}
		if use == metarRates {
			out.ids = append(out.ids, pm.inputID)
			stale := pm.staleAt
			out.staleAt = minTimePtr(out.staleAt, &stale)
			if out.station == "" {
				out.station, out.category = pm.selected.Station.ICAO, pm.selected.Category
			}
		}
	}
	return out
}

func evaluateDewpointCheck(wctx *aerodromeWeatherContext, in EvalInput) (*Finding, *NotCheckedItem) {
	icao := wctx.aerodrome.Aerodrome.ICAO
	minSpread := in.Minima.Data.TempDewpointSpreadGreenMinC
	found := collectDewpoint(wctx, minSpread)
	merged := found.merged

	if merged == nil {
		if !found.rates {
			gap := "TAF has no T/Td"
			if len(wctx.ratedMetars) > 0 {
				gap = "no METAR which can give green"
			}
			nc := NotCheckedItem{
				ID:     mustUUIDv7(),
				Item:   fmt.Sprintf("%s temp/dewpoint spread (%s)", icao, gap),
				Reason: ReasonNotProvided,
			}
			return nil, &nc
		}
		// under 2 h the missing values of the local METARs are only listed
		if found.listedOnly {
			_, listed := missingMetarDewpointResult(icao, minSpread, "", "", nil, nil)
			return nil, listed
		}
		return missingMetarDewpointResult(
			icao,
			minSpread,
			found.station,
			found.category,
			found.staleAt,
			found.ids,
		)
	}

	applyWeatherGapCap(merged, wctx, rules.CheckDewpointSpread)
	f := buildDewpointFinding(icao, merged, minSpread, wctx)
	return &f, nil
}

func rateMetarDewpoint(pm preparedMetar, minSpread float64) mergedWeatherCheck {
	spread := *pm.metar.SpreadC
	stale := pm.staleAt
	basis := BasisPersonal
	rating := RatingGreen
	if spread < minSpread-floatEps {
		rating = RatingAmber
	}
	return mergedWeatherCheck{
		rating:            rating,
		basis:             &basis,
		stationICAO:       pm.selected.Station.ICAO,
		stationCategory:   pm.selected.Category,
		sourceKind:        sourceMetar,
		dewSpreadC:        &spread,
		tempC:             pm.metar.TempC,
		dewpointC:         pm.metar.DewpointC,
		inputIDs:          []uuid.UUID{pm.inputID},
		staleAt:           &stale,
		hasOwnOrRefSource: isOwnOrRefCategory(pm.selected.Category),
	}
}

func buildDewpointFinding(
	icao string,
	merged *mergedWeatherCheck,
	minSpread float64,
	wctx *aerodromeWeatherContext,
) Finding {
	vals := map[string]any{
		valKeyUnit:            rules.UnitCelsius,
		valKeyRawValue:        *merged.dewSpreadC,
		valKeyDisplayValue:    fmt.Sprintf("%.1f", *merged.dewSpreadC),
		"personal_limit_c":    minSpread,
		valKeyStationICAO:     merged.stationICAO,
		valKeyStationCategory: merged.stationCategory,
	}
	if merged.tempC != nil {
		vals["temp_c"] = *merged.tempC
	}
	if merged.dewpointC != nil {
		vals["dewpoint_c"] = *merged.dewpointC
	}

	srcLabel := formatSourceLabel(merged.stationICAO, sourceMetar)
	var reason string
	switch merged.rating {
	case RatingAmber:
		reason = fmt.Sprintf(
			"Temp/dewpoint spread %.1f C < %.1f C personal limit (%s)",
			*merged.dewSpreadC,
			minSpread,
			srcLabel,
		)
	case RatingPurple:
		gapReason := resolveWeatherCapReason(merged, wctx)
		reason = fmt.Sprintf(
			"Temp/dewpoint spread %.1f C (%s): %s",
			*merged.dewSpreadC,
			srcLabel,
			gapReason,
		)
		if headline, ok := wctx.headline(rules.CheckDewpointSpread, gapReason); ok {
			reason = headline
		}
	default:
		reason = fmt.Sprintf("Temp/dewpoint spread %.1f C (%s)", *merged.dewSpreadC, srcLabel)
	}

	code := rules.CheckDewpointSpread
	rating := merged.rating
	return Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &code,
		Subject:   icao,
		Rating:    &rating,
		SubType:   merged.subType,
		Basis:     merged.basis,
		Reason:    reason,
		Values:    vals,
		StaleAt:   merged.staleAt,
		InputIDs:  dedupUUIDs(merged.inputIDs),
	}
}

func missingMetarDewpointResult(
	icao string,
	minSpread float64,
	stationICAO string,
	stationCategory string,
	staleAt *time.Time,
	inputIDs []uuid.UUID,
) (*Finding, *NotCheckedItem) {
	code := rules.CheckDewpointSpread
	rating := RatingPurple
	sub := SubTypeIncomplete
	f := Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &code,
		Subject:   icao,
		Rating:    &rating,
		SubType:   &sub,
		Reason:    fmt.Sprintf("Temp/dewpoint spread unavailable at %s: METAR missing temperature/dewpoint", icao),
		Values: map[string]any{
			valKeyUnit:            rules.UnitCelsius,
			"personal_limit_c":    minSpread,
			valKeyStationICAO:     stationICAO,
			valKeyStationCategory: stationCategory,
		},
		StaleAt:  staleAt,
		InputIDs: dedupUUIDs(inputIDs),
	}
	nc := NotCheckedItem{
		ID:     mustUUIDv7(),
		Item:   fmt.Sprintf("%s dewpoint spread (METAR missing temperature/dewpoint)", icao),
		Reason: ReasonMissing,
	}
	return &f, &nc
}

func isEscalatingWeatherRating(rating string) bool {
	return rating == RatingRed || rating == RatingAmber || rating == RatingPurple
}

// limitTo sets what the candidate of a METAR may do for a check.
func (c *mergedWeatherCheck) limitTo(wctx *aerodromeWeatherContext, pm preparedMetar, check string) {
	c.use, c.sensorMissing = metarUse(wctx, pm, check), sensorMissing(pm, check)
	// a METAR which may only worsen must not turn an unknown check into an incomplete one
	if c.use != metarRates && isIncomplete(c.rating, deref(c.subType)) && !hasRatingReport(wctx, check) {
		c.use = metarNote
	}
}

func hasRatingReport(wctx *aerodromeWeatherContext, check string) bool {
	return len(wctx.overlappingTafs) > 0 || slices.ContainsFunc(wctx.ratedMetars, func(pm preparedMetar) bool {
		return metarUse(wctx, pm, check) == metarRates
	})
}

func mergeWeatherCandidate(curr *mergedWeatherCheck, cand mergedWeatherCheck) *mergedWeatherCheck {
	if curr == nil {
		if !cand.use.admits(cand.rating, cand.subType, cand.sensorMissing) {
			return nil
		}
		cp := cand
		return &cp
	}

	if !cand.use.admits(cand.rating, cand.subType, cand.sensorMissing) {
		return curr
	}

	combinedIDs := appendSliceCopy(curr.inputIDs, cand.inputIDs)
	earliestStale := minTimePtr(curr.staleAt, cand.staleAt)

	curRank := weather.RatingRank(curr.rating)
	candRank := weather.RatingRank(cand.rating)

	winner := *curr
	if candRank > curRank || (candRank == curRank && isWeatherNumericallyWorse(cand, *curr)) {
		winner = cand
	}
	if winner.tafTrendLabel == "" && cand.tafTrendLabel != "" {
		winner.tafTrendLabel = cand.tafTrendLabel
		winner.tafTrendRating = cand.tafTrendRating
	}
	winner.hasOwnOrRefSource = curr.hasOwnOrRefSource || cand.hasOwnOrRefSource
	// as in the merge of TAF groups, a measured ceiling does not hide an unreadable one of the same rating
	if curr.rating == RatingPurple && cand.rating == RatingPurple {
		winner.ceilingUnknown = curr.ceilingUnknown || cand.ceilingUnknown
		winner.unreadable = cmp.Or(curr.unreadable, cand.unreadable)
	}
	winner.inputIDs = combinedIDs
	winner.staleAt = earliestStale
	return &winner
}

func isOwnOrRefCategory(cat string) bool {
	return cat == weather.StationCategoryOwn || cat == weather.StationCategoryReference
}

func isWeatherNumericallyWorse(cand, curr mergedWeatherCheck) bool {
	if cand.adjustedCeilFt != nil && curr.adjustedCeilFt != nil {
		return *cand.adjustedCeilFt < *curr.adjustedCeilFt
	}
	if cand.adjustedCeilFt != nil && curr.adjustedCeilFt == nil {
		return true
	}
	if cand.visM != nil && curr.visM != nil {
		return *cand.visM < *curr.visM
	}
	if cand.visM != nil && curr.visM == nil {
		return true
	}
	if cand.dewSpreadC != nil && curr.dewSpreadC != nil {
		return *cand.dewSpreadC < *curr.dewSpreadC
	}
	return false
}

func applyWeatherGapCap(m *mergedWeatherCheck, wctx *aerodromeWeatherContext, check string) {
	if m == nil || m.rating != RatingGreen {
		return
	}
	if reason := wctx.gapCapReason(check); reason != "" {
		sub := SubTypeIncomplete
		m.rating = RatingPurple
		m.subType = &sub
		m.capReason = reason
		return
	}
	if !m.hasOwnOrRefSource {
		sub := SubTypeIncomplete
		m.rating = RatingPurple
		m.subType = &sub
		m.capReason = fmt.Sprintf("only %s station %s available", distantName(m.stationCategory), m.stationICAO)
	}
}

func resolveWeatherCapReason(m *mergedWeatherCheck, wctx *aerodromeWeatherContext) string {
	if m != nil && m.capReason != "" {
		return m.capReason
	}
	return wctx.weatherGapCapReason
}

func resolveCeilingState(m *mergedWeatherCheck) string {
	switch {
	case m.rating == RatingUnknown:
		return CeilingStateUnavailable
	case m.ceilingUnknown && m.rating == RatingPurple:
		return CeilingStateUnreadable
	case m.adjustedCeilFt != nil:
		return CeilingStateMeasured
	case m.ceilingUnknown:
		return CeilingStateUnreadable
	default:
		return CeilingStateNoCeiling
	}
}

func formatNilCeilingReason(
	icao string,
	src string,
	m *mergedWeatherCheck,
	wctx *aerodromeWeatherContext,
) string {
	switch m.rating {
	case RatingUnknown:
		return fmt.Sprintf("Ceiling unavailable at %s (%s)", icao, src)
	case RatingPurple:
		gapReason := resolveWeatherCapReason(m, wctx)
		if m.ceilingUnknown && m.unreadable != "" {
			return fmt.Sprintf("Ceiling group unreadable at %s (%s): %s", icao, src, m.unreadable)
		}
		if headline, ok := wctx.headline(rules.CheckCeiling, gapReason); ok {
			return headline
		}
		if m.ceilingUnknown {
			if gapReason != "" {
				return fmt.Sprintf("Ceiling group unreadable at %s (%s): %s", icao, src, gapReason)
			}
			return fmt.Sprintf("Ceiling group unreadable at %s (%s)", icao, src)
		}
		if gapReason != "" {
			return fmt.Sprintf("No ceiling at %s (%s): %s", icao, src, gapReason)
		}
		return fmt.Sprintf("Ceiling group unreadable at %s (%s)", icao, src)
	default:
		label := m.cloudLabel
		if label == "" {
			label = "no ceiling"
		}
		return fmt.Sprintf("CIG %s at %s (%s)", label, icao, src)
	}
}

func formatCeilingReason(
	icao string,
	m *mergedWeatherCheck,
	personalMinFt int,
	ceilingRedFt int,
	wctx *aerodromeWeatherContext,
) string {
	src := formatSourceWithSub(m.stationICAO, m.sourceKind, icao, wctx) + periodSuffix(m.rating, m.period)
	if m.adjustedCeilFt == nil {
		return formatNilCeilingReason(icao, src, m, wctx)
	}

	fieldStr := formatFeet(max(0, *m.adjustedCeilFt))
	detail := src
	if m.stationICAO != icao && m.rawBaseFt != nil && m.elevDiffFt != 0 {
		cloudPart := m.cloudLabel
		if cloudPart == "" {
			cloudPart = fmt.Sprintf("%d ft", *m.rawBaseFt)
		}
		detail = fmt.Sprintf("%s %s, %+d ft elev", m.stationICAO, cloudPart, m.elevDiffFt) +
			periodSuffix(m.rating, m.period)
	}

	calloutSuffix := formatCalloutSuffix(m.callout, m.period)
	switch m.rating {
	case RatingUnknown:
		return fmt.Sprintf("Ceiling unavailable at %s (%s)", icao, detail)
	case RatingRed:
		return fmt.Sprintf("CIG %s at %s (%s) < %s legal/safety limit%s",
			fieldStr, icao, detail, formatFeet(ceilingRedFt), calloutSuffix)
	case RatingAmber:
		if m.callout != "" {
			return fmt.Sprintf("CIG %s at %s (%s)%s", fieldStr, icao, detail, calloutSuffix)
		}
		return fmt.Sprintf("CIG %s at %s (%s) < %s personal limit",
			fieldStr, icao, detail, formatFeet(personalMinFt))
	case RatingPurple:
		gapReason := resolveWeatherCapReason(m, wctx)
		if headline, ok := wctx.headline(rules.CheckCeiling, gapReason); ok {
			return headline
		}
		if gapReason == "" {
			gapReason = "ceiling group partially unreadable"
			if m.unreadable != "" {
				gapReason += ": " + m.unreadable
			}
		}
		return fmt.Sprintf("CIG %s at %s (%s): %s", fieldStr, icao, detail, gapReason)
	default:
		return fmt.Sprintf("CIG %s at %s (%s)", fieldStr, icao, detail)
	}
}

func formatNilVisibilityReason(icao, src string, m *mergedWeatherCheck, wctx *aerodromeWeatherContext) string {
	switch {
	case m.rating == RatingUnknown:
		return fmt.Sprintf("Visibility unavailable at %s (%s)", icao, src)
	case m.rating != RatingPurple:
		return fmt.Sprintf("Visibility clear at %s (%s)", icao, src)
	case m.unreadable != "":
		return fmt.Sprintf("Visibility group missing or unreadable at %s (%s): %s", icao, src, m.unreadable)
	}
	gapReason := resolveWeatherCapReason(m, wctx)
	if headline, ok := wctx.headline(rules.CheckVisibility, gapReason); ok {
		return headline
	}
	if gapReason != "" {
		return fmt.Sprintf("Visibility at %s (%s): %s", icao, src, gapReason)
	}
	return fmt.Sprintf("Visibility group missing or unreadable at %s (%s)", icao, src)
}

func formatVisibilityReason(
	icao string,
	m *mergedWeatherCheck,
	personalMinKm float64,
	visRedKm float64,
	wctx *aerodromeWeatherContext,
) string {
	src := formatSourceWithSub(m.stationICAO, m.sourceKind, icao, wctx) + periodSuffix(m.rating, m.period)
	if m.visM == nil {
		return formatNilVisibilityReason(icao, src, m, wctx)
	}

	const visTenKmM = 10000
	visKm := float64(*m.visM) / metersPerKilometer
	visStr := fmt.Sprintf("%.1f km", visKm)
	if *m.visM >= visTenKmM {
		visStr = ">= 10 km"
	}
	calloutSuffix := formatCalloutSuffix(m.callout, m.period)

	switch m.rating {
	case RatingUnknown:
		return fmt.Sprintf("Visibility unavailable at %s (%s)", icao, src)
	case RatingRed:
		return fmt.Sprintf("VIS %s at %s < %.1f km legal limit (%s)%s", visStr, icao, visRedKm, src, calloutSuffix)
	case RatingAmber:
		if m.callout != "" {
			return fmt.Sprintf("VIS %s at %s (%s)%s", visStr, icao, src, calloutSuffix)
		}
		return fmt.Sprintf("VIS %s at %s < %.1f km personal limit (%s)", visStr, icao, personalMinKm, src)
	case RatingPurple:
		gapReason := resolveWeatherCapReason(m, wctx)
		if headline, ok := wctx.headline(rules.CheckVisibility, gapReason); ok {
			return headline
		}
		if gapReason == "" {
			gapReason = "visibility group partially unreadable"
		}
		return fmt.Sprintf("VIS %s at %s (%s): %s", visStr, icao, src, gapReason)
	default:
		return fmt.Sprintf("VIS %s at %s (%s)", visStr, icao, src)
	}
}

func formatHazardReason(check, name, icao string, m *mergedWeatherCheck, wctx *aerodromeWeatherContext) string {
	src := formatSourceWithSub(m.stationICAO, m.sourceKind, icao, wctx) + periodSuffix(m.rating, m.period)
	calloutSuffix := formatCalloutSuffix(m.callout, m.period)
	switch m.rating {
	case RatingUnknown:
		return fmt.Sprintf("%s status unavailable at %s (%s)", name, icao, src)
	case RatingRed:
		return fmt.Sprintf("%s active at %s (%s)%s", name, icao, src, calloutSuffix)
	case RatingAmber:
		verb := "forecast"
		if m.callout == weather.CalloutRecentWeather {
			verb = "reported"
		}
		return fmt.Sprintf("%s %s at %s (%s)%s", name, verb, icao, src, calloutSuffix)
	case RatingPurple:
		gapReason := resolveWeatherCapReason(m, wctx)
		if headline, ok := wctx.headline(check, gapReason); ok {
			return headline
		}
		if gapReason == "" {
			gapReason = reasonWeatherSensorInop
		}
		return fmt.Sprintf("No %s reported at %s (%s): %s", strings.ToLower(name), icao, src, gapReason)
	default:
		return fmt.Sprintf("No %s at %s (%s)", strings.ToLower(name), icao, src)
	}
}

func formatSourceWithSub(stationICAO, sourceKind, targetICAO string, wctx *aerodromeWeatherContext) string {
	base := formatSourceLabel(stationICAO, sourceKind)
	if stationICAO != "" && stationICAO != targetICAO && wctx.tafSubstitute == stationICAO && sourceKind == sourceTaf {
		return fmt.Sprintf("%s substituting for %s", base, targetICAO)
	}
	if stationICAO != "" && stationICAO != targetICAO &&
		wctx.metarSubstitute == stationICAO && sourceKind == sourceMetar {
		return fmt.Sprintf("%s substituting for %s", base, targetICAO)
	}
	return base
}

func formatSourceLabel(stationICAO, sourceKind string) string {
	if stationICAO == "" {
		return strings.ToUpper(sourceKind)
	}
	return fmt.Sprintf("%s %s", stationICAO, strings.ToUpper(sourceKind))
}

func formatCalloutSuffix(callout, period string) string {
	// a probability group is already named by its period
	if strings.TrimSpace(callout) == "" || strings.HasPrefix(period, callout+" ") {
		return ""
	}
	return " (" + callout + ")"
}

func describeSkyLabel(el weather.Elements) string {
	if el.CAVOK {
		return "CAVOK"
	}
	if el.VerticalVisibilityFt != nil {
		return fmt.Sprintf("VV%03d", *el.VerticalVisibilityFt/cloudBaseDivisor)
	}
	for _, cl := range el.Clouds {
		if (cl.Cover == cloudCoverBKN || cl.Cover == cloudCoverOVC) && cl.BaseFtAGL != nil {
			return fmt.Sprintf("%s%03d%s", cl.Cover, *cl.BaseFtAGL/cloudBaseDivisor, cl.ConvectiveType)
		}
	}
	if len(el.Clouds) > 0 {
		cl := el.Clouds[0]
		if cl.BaseFtAGL != nil {
			return fmt.Sprintf("%s%03d%s", cl.Cover, *cl.BaseFtAGL/cloudBaseDivisor, cl.ConvectiveType)
		}
		return cl.Cover
	}
	if el.ClearClouds {
		return "NSC"
	}
	return ""
}

func describeTafCeilingLabel(eval weather.TafEvalResult, cr weather.CheckRating) string {
	if cr.RawBaseAtStationFt != nil {
		return matchTafBaseCeilingLabel(eval, *cr.RawBaseAtStationFt)
	}
	if cr.Rating == RatingPurple || cr.Rating == RatingUnknown {
		return matchTafUnknownCeilingLabel(eval)
	}
	for _, seg := range eval.PrevailingSegments {
		if lbl := describeSkyLabel(seg.Elements); lbl != "" {
			return lbl
		}
	}
	return ""
}

func matchTafBaseCeilingLabel(eval weather.TafEvalResult, rawBaseFt int) string {
	for _, seg := range eval.PrevailingSegments {
		if lbl := matchCeilingLabel(seg.Elements, rawBaseFt); lbl != "" {
			return lbl
		}
	}
	for _, g := range eval.OverlappingChangeGroups {
		if lbl := matchCeilingLabel(g.Elements, rawBaseFt); lbl != "" {
			return lbl
		}
	}
	return fmt.Sprintf("BKN%03d", rawBaseFt/cloudBaseDivisor)
}

func matchTafUnknownCeilingLabel(eval weather.TafEvalResult) string {
	for _, seg := range eval.PrevailingSegments {
		if lbl := describeUnknownCeilingLabel(seg.Elements); lbl != "" {
			return lbl
		}
	}
	for _, g := range eval.OverlappingChangeGroups {
		if lbl := describeUnknownCeilingLabel(g.Elements); lbl != "" {
			return lbl
		}
	}
	return ""
}

func describeUnknownCeilingLabel(el weather.Elements) string {
	const unknownCloudSlashes = "///"
	if !el.CeilingUnknown {
		return ""
	}
	for _, cl := range el.Clouds {
		if cl.Cover == "VV" && cl.BaseFtAGL == nil {
			return "VV" + unknownCloudSlashes
		}
		if (cl.Cover == cloudCoverBKN || cl.Cover == cloudCoverOVC) && cl.BaseFtAGL == nil {
			return cl.Cover + unknownCloudSlashes + cl.ConvectiveType
		}
		if cl.Cover == unknownCloudSlashes {
			if cl.BaseFtAGL != nil {
				return fmt.Sprintf("///%03d%s", *cl.BaseFtAGL/cloudBaseDivisor, cl.ConvectiveType)
			}
			return unknownCloudSlashes + unknownCloudSlashes + cl.ConvectiveType
		}
	}
	return ""
}

func matchCeilingLabel(el weather.Elements, rawBaseFt int) string {
	if el.VerticalVisibilityFt != nil && *el.VerticalVisibilityFt == rawBaseFt {
		return fmt.Sprintf("VV%03d", rawBaseFt/cloudBaseDivisor)
	}
	for _, cl := range el.Clouds {
		isCeilingCover := cl.Cover == cloudCoverBKN || cl.Cover == cloudCoverOVC
		if isCeilingCover && cl.BaseFtAGL != nil && *cl.BaseFtAGL == rawBaseFt {
			return fmt.Sprintf("%s%03d%s", cl.Cover, rawBaseFt/cloudBaseDivisor, cl.ConvectiveType)
		}
	}
	return ""
}

func formatFeet(ft int) string {
	const thousand = 1000
	if ft >= thousand {
		return fmt.Sprintf("%d,%03d ft", ft/thousand, ft%thousand)
	}
	return fmt.Sprintf("%d ft", ft)
}

func recordMissingInput(
	wctx *aerodromeWeatherContext,
	stationICAO string,
	source string,
	status string,
	expectedAt *time.Time,
) {
	wctx.missingItems = append(wctx.missingItems, InputsStatusMissingItem{
		Subject:    stationICAO,
		Source:     source,
		Status:     status,
		ExpectedAt: expectedAt,
	})

	reason := ReasonMissing
	item := fmt.Sprintf("%s %s", stationICAO, strings.ToUpper(source))
	switch status {
	case InputStatusNotYetAvailable:
		reason = ReasonNotYetAvailable
	case InputStatusStale:
		reason = ReasonStale
	}
	wctx.notChecked = append(wctx.notChecked, NotCheckedItem{
		ID:         mustUUIDv7(),
		Item:       item,
		Reason:     reason,
		ResolvesAt: expectedAt,
	})
}

func compassDirection(bearingDeg int) string {
	dirs := [8]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}
	const sectorDeg = 45.0
	const halfSector = 22.5
	const fullCircle = 360.0
	const totalSectors = 8
	idx := int(math.Floor(math.Mod(float64(bearingDeg)+halfSector, fullCircle)/sectorDeg)) % totalSectors
	return dirs[idx]
}

func collectInputIDsForSubject(inputs []SnapshotInput, subject string) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(inputs))
	for _, inp := range inputs {
		if inp.Subject == subject {
			ids = append(ids, inp.ID)
		}
	}
	return ids
}

func unknownCheckFinding(checkCode, icao, reason string) Finding {
	c := checkCode
	r := RatingUnknown
	return Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &c,
		Subject:   icao,
		Rating:    &r,
		Reason:    reason,
		Values:    map[string]any{},
		InputIDs:  []uuid.UUID{},
	}
}
