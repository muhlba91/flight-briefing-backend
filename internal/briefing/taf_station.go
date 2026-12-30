package briefing

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const wordUnreadable = "unreadable groups"

// otherReport is a METAR or TAF answer of another station than the aerodrome, while it can count for the rating.
type otherReport struct {
	inputID uuid.UUID
	station weather.SelectedStation
	// unread is set when a part of the answer cannot be read or trusted
	unread bool
}

// processOtherMetar processes the METAR of another station than the aerodrome. What cannot be read of it bars green
// only for the checks which the METAR of the aerodrome itself does not cover, so it is kept apart.
func processOtherMetar(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	var inputID uuid.UUID
	reason := capsApart(wctx, func() {
		inputID = processStationMetar(wctx, sr, ad, nowUTC, mode, thresholds)
		if slices.ContainsFunc(wctx.ratedMetars, func(pm preparedMetar) bool {
			return pm.inputID == inputID && pm.hasUnknownToks
		}) {
			wctx.hasUnknownTokens = true
		}
	})
	wctx.otherMetarCapReason = cmp.Or(wctx.otherMetarCapReason, reason)
	if stationMetarUse(ad.Role, sr.Selected, mode) != metarNote {
		wctx.otherMetars = append(wctx.otherMetars, otherReport{
			inputID: inputID, station: sr.Selected, unread: reason != "",
		})
	}
}

// processOtherTaf is processOtherMetar for the TAF of another station.
func processOtherTaf(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) {
	var inputID uuid.UUID
	reason := capsApart(wctx, func() {
		inputID = processStationTaf(wctx, sr, ad, nowUTC, thresholds)
	})
	wctx.otherTafCapReason = cmp.Or(wctx.otherTafCapReason, reason)
	wctx.otherTafs = append(wctx.otherTafs, otherReport{inputID: inputID, station: sr.Selected, unread: reason != ""})
}

// processOwnTaf processes the TAF of the aerodrome itself and remembers an answer which cannot be trusted in full.
func processOwnTaf(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	thresholds weather.TafThresholds,
) {
	failed := len(wctx.failedInputs)
	processStationTaf(wctx, sr, ad, nowUTC, thresholds)
	if sr.TafParseErr != nil || len(wctx.failedInputs) > failed {
		wctx.ownTafDoubtful = true
	}
}

// capsApart runs process and returns why its report bars green, which it keeps from the aerodrome as a whole.
func capsApart(wctx *aerodromeWeatherContext, process func()) string {
	unknown, failed := wctx.hasUnknownTokens, wctx.failedCapReason
	wctx.hasUnknownTokens, wctx.failedCapReason = false, ""
	process()
	reason := wctx.failedCapReason
	if wctx.hasUnknownTokens {
		reason = capReasonUnknownGroup
	}
	wctx.hasUnknownTokens, wctx.failedCapReason = unknown, failed
	return reason
}

// gapCapReason says why a green check is not to be trusted, or is empty.
func (wctx *aerodromeWeatherContext) gapCapReason(check string) string {
	reason := wctx.weatherGapCapReason
	if !ownMetarComplete(wctx, check) {
		reason = cmp.Or(reason, wctx.otherMetarCapReason)
	}
	if !ownTafComplete(wctx, check) {
		reason = cmp.Or(reason, wctx.otherTafCapReason)
	}
	return reason
}

// setViaStation names the station pinned for its TAF which decides a finding, with its distance and elevation
// difference. The reason does not change.
func setViaStation(f *Finding, wctx *aerodromeWeatherContext, icao string) {
	// a later pass can give the check to another station, while the values still name the one of the window; without
	// via_station, an elevation difference is one of the check itself and stays
	if _, named := f.Values[valKeyViaStation]; named {
		for _, key := range []string{valKeyViaStation, valKeyDistanceNM, valKeyElevDiffFt} {
			delete(f.Values, key)
		}
	}
	for _, sr := range wctx.aerodrome.Stations {
		if sr.Selected.Station.ICAO == icao && isTafStation(sr.Selected) {
			f.Values[valKeyViaStation] = icao
			f.Values[valKeyDistanceNM] = sr.Selected.DistanceNM
			f.Values[valKeyElevDiffFt] = sr.Selected.ElevDiffFt
			return
		}
	}
}

func applyViaStations(findings []Finding, wctx *aerodromeWeatherContext) {
	for i := range findings {
		if icao, ok := findings[i].Values[valKeyStationICAO].(string); ok {
			setViaStation(&findings[i], wctx, icao)
		}
	}
}

// reportTafStationMetars gives one note for each other station, with what its METAR says and no check rates, as the
// METAR of the aerodrome itself is complete for it.
func reportTafStationMetars(wctx *aerodromeWeatherContext, in EvalInput) ([]Finding, error) {
	var notes []Finding
	for _, station := range wctx.otherMetars {
		words, issued, err := leftOutOfMetar(wctx, station, in)
		if err != nil {
			return nil, err
		}
		// what cannot be read sets no cap while the own METAR is complete
		if station.unread && slices.ContainsFunc(weatherCheckCodes(), func(check string) bool {
			return ownMetarComplete(wctx, check)
		}) {
			words.word(wordUnreadable)
		}
		if len(words.words) > 0 {
			notes = append(notes, tafStationNote(wctx.aerodrome.Aerodrome.ICAO, station, issued, words.words, in))
		}
	}
	return notes, nil
}

// leftOutOfMetar collects what the METAR of a station says over the window and shortly after it which no check
// rates, with its issue time.
func leftOutOfMetar(
	wctx *aerodromeWeatherContext,
	station otherReport,
	in EvalInput,
) (reportHazards, *time.Time, error) {
	var words reportHazards
	var issued *time.Time
	for _, pm := range wctx.ratedMetars {
		if pm.inputID != station.inputID {
			continue
		}
		at := pm.metar.IssuedAtUTC.UTC()
		issued = &at
		if err := addLeftOut(&words, wctx, pm, in); err != nil {
			return words, nil, err
		}
	}
	for _, pm := range wctx.afterMetars {
		if pm.inputID != station.inputID {
			continue
		}
		if err := addLeftOutAfter(&words, wctx, pm, in); err != nil {
			return words, nil, err
		}
	}
	return words, issued, nil
}

// reportOtherTafs gives one note for each other station, with what its TAF says and no check rates, as the TAF of
// the aerodrome itself is complete for it.
func reportOtherTafs(wctx *aerodromeWeatherContext, in EvalInput) ([]Finding, error) {
	var notes []Finding
	for _, station := range wctx.otherTafs {
		words, issued, err := leftOutOfTaf(wctx, station, in)
		if err != nil {
			return nil, err
		}
		// what cannot be read sets no cap while the own TAF is complete
		if station.unread && slices.ContainsFunc(weatherCheckCodes(), func(check string) bool {
			return ownTafComplete(wctx, check)
		}) {
			words.word(wordUnreadable)
		}
		if len(words.words) > 0 {
			notes = append(notes, otherTafNote(wctx.aerodrome.Aerodrome.ICAO, station, issued, words.words, in))
		}
	}
	return notes, nil
}

// leftOutOfTaf is leftOutOfMetar for a TAF.
func leftOutOfTaf(
	wctx *aerodromeWeatherContext,
	station otherReport,
	in EvalInput,
) (reportHazards, *time.Time, error) {
	var words reportHazards
	var issued *time.Time
	add := func(pt preparedTaf, addParts func(*reportHazards, *aerodromeWeatherContext, preparedTaf, EvalInput) error) error {
		if pt.inputID != station.inputID {
			return nil
		}
		if at := pt.taf.IssuedAtUTC.UTC(); !at.IsZero() {
			issued = &at
		}
		return addParts(&words, wctx, pt, in)
	}
	for _, pt := range wctx.overlappingTafs {
		if err := add(pt, addLeftOutTaf); err != nil {
			return words, nil, err
		}
	}
	for _, pt := range wctx.afterTafs {
		if err := add(pt, addLeftOutTafAfter); err != nil {
			return words, nil, err
		}
	}
	return words, issued, nil
}

// addLeftOutAfter adds what the trends of a METAR say shortly after the window, which no other note names.
func addLeftOutAfter(h *reportHazards, wctx *aerodromeWeatherContext, pm preparedMetar, in EvalInput) error {
	leftOut := func(check string) bool { return metarUse(wctx, pm, check) >= metarHazards }

	for _, el := range trendElements(pm.eval.OverlappingTrends) {
		addLeftOutElements(h, wctx, pm.selected, el, leftOut, in)
	}
	if !leftOut(rules.CheckSurfaceWind) {
		return nil
	}
	return addWindsOverLimit(h, wctx, afterMetarTrendWinds(pm), in)
}

// addLeftOutElements adds what the conditions of one part of a report say for the checks which leave it out.
func addLeftOutElements(
	h *reportHazards,
	wctx *aerodromeWeatherContext,
	station weather.SelectedStation,
	el weather.Elements,
	leftOut func(check string) bool,
	in EvalInput,
) {
	if leftOut(rules.CheckVisibility) {
		addLeftOutVisibility(h, el, in)
	}
	if leftOut(rules.CheckCeiling) {
		addLeftOutCeiling(h, el, station.Station.ElevationFt, wctx.aerodrome.Aerodrome.ElevationFt, in)
	}
	if leftOut(rules.CheckThunderstorm) && el.WeatherUnknown {
		h.word("present weather not reported")
	}
	if leftOut(rules.CheckSurfaceWind) {
		addRunwayShear(h, el)
	}
}

// addLeftOutTaf is addLeftOut for a TAF, with its change groups and wind modifiers.
func addLeftOutTaf(h *reportHazards, wctx *aerodromeWeatherContext, pt preparedTaf, in EvalInput) error {
	leftOut := func(check string) bool { return !tafCounts(wctx, pt, check, "") }

	for _, el := range tafElements(pt.eval) {
		addLeftOutElements(h, wctx, pt.selected, el, leftOut, in)
	}
	if !leftOut(rules.CheckSurfaceWind) {
		return nil
	}
	return addWindsOverLimit(h, wctx, extractTafWindInputs(pt, wctx.aerodrome), in)
}

// addLeftOutTafAfter is addLeftOutAfter for a TAF.
func addLeftOutTafAfter(h *reportHazards, wctx *aerodromeWeatherContext, pt preparedTaf, in EvalInput) error {
	leftOut := func(check string) bool { return !tafCountsAfter(wctx, pt, check, "") }

	for _, el := range tafElements(pt.eval) {
		addLeftOutElements(h, wctx, pt.selected, el, leftOut, in)
	}
	if !leftOut(rules.CheckSurfaceWind) {
		return nil
	}
	return addWindsOverLimit(h, wctx, afterTafWinds(pt, wctx), in)
}

func weatherCheckCodes() []string {
	return []string{
		rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm, rules.CheckFreezingPrecip,
		rules.CheckDewpointSpread, rules.CheckSurfaceWind,
	}
}

// addLeftOut adds what a METAR and its trends over the window say which would not rate green, for each check which
// leaves it out.
func addLeftOut(h *reportHazards, wctx *aerodromeWeatherContext, pm preparedMetar, in EvalInput) error {
	leftOut := func(check string) bool { return metarUse(wctx, pm, check) >= metarHazards }

	for _, el := range append([]weather.Elements{pm.metar.Elements}, trendElements(pm.eval.OverlappingTrends)...) {
		addLeftOutElements(h, wctx, pm.selected, el, leftOut, in)
	}
	if leftOut(rules.CheckSurfaceWind) {
		if err := addLeftOutWind(h, wctx, pm, in); err != nil {
			return err
		}
	}
	spread := pm.metar.SpreadC
	if leftOut(rules.CheckDewpointSpread) && spread != nil &&
		*spread < in.Minima.Data.TempDewpointSpreadGreenMinC-floatEps {
		h.word(fmt.Sprintf("Temp/dewpoint spread %.1f C", *spread))
	}
	return nil
}

func addRunwayShear(h *reportHazards, el weather.Elements) {
	for _, group := range el.UnratedHazards() {
		if isRunwayShear(group) {
			h.word(group)
		}
	}
}

func addLeftOutCeiling(h *reportHazards, el weather.Elements, stationElevFt, fieldElevFt int, in EvalInput) {
	if el.CeilingUnknown {
		h.word("cloud base not readable")
	}
	if el.CeilingFtAGL == nil {
		return
	}
	ceiling := max(0, weather.AdjustCeilingForElevation(*el.CeilingFtAGL, stationElevFt, fieldElevFt))
	if ceiling < in.Minima.Data.CeilingAALGreenMinFt {
		h.word(fmt.Sprintf("Ceiling %d ft", ceiling))
	}
}

// addLeftOutVisibility names a low visibility, fog and other obscurations where no good visibility is given, and
// precipitation.
func addLeftOutVisibility(h *reportHazards, el weather.Elements, in EvalInput) {
	minimum := int(math.Round(in.Minima.Data.VisibilityGreenMinKm * metersPerKilometer))
	low := el.VisibilityM != nil && *el.VisibilityM < minimum
	if low {
		if len(el.FogGroups()) > 0 {
			h.word("Fog")
		} else {
			h.word(fmt.Sprintf("Visibility %.1f km", float64(*el.VisibilityM)/metersPerKilometer))
		}
	}
	if el.VisibilityM == nil && !el.CAVOK {
		addObscurations(h, el)
	}
	for _, w := range el.Weather {
		if len(w.Precipitation) > 0 && !slices.Contains(el.UnratedHazards(), w.Raw) &&
			!slices.Contains(w.Descriptors, "TS") && !slices.Contains(w.Descriptors, "FZ") {
			h.word(w.Raw)
		}
	}
}

func addObscurations(h *reportHazards, el weather.Elements) {
	if len(el.FogGroups()) > 0 {
		h.word("Fog")
	}
	for _, w := range el.Weather {
		if len(w.Obscuration) > 0 && !slices.Contains(w.Obscuration, "FG") && w.Intensity != "VC" {
			h.word(w.Raw)
		}
	}
}

func addLeftOutWind(h *reportHazards, wctx *aerodromeWeatherContext, pm preparedMetar, in EvalInput) error {
	var cases []crosswind.WindInput
	add := func(wind *weather.Wind) {
		cases = append(cases, packGroupWindInput(
			wind, pm.selected.Station.ICAO, pm.selected.Category, crosswind.SourceMetar, pm.metar.IssuedAtUTC, nil,
		))
	}
	if wind := pm.metar.Elements.Wind; wind != nil {
		add(wind)
	}
	for _, trend := range pm.eval.TrendWinds {
		add(&trend.Wind)
	}
	return addWindsOverLimit(h, wctx, cases, in)
}

// addWindsOverLimit names the wind checks which the winds would rate over a limit.
func addWindsOverLimit(
	h *reportHazards,
	wctx *aerodromeWeatherContext,
	cases []crosswind.WindInput,
	in EvalInput,
) error {
	if len(cases) == 0 {
		return nil
	}
	aircraft, fixed, personal := windLimits(in)
	res, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: wctx.aerodrome.Aerodrome.ICAO,
		Runways:       wctx.aerodrome.Runways,
		WindCases:     cases,
		Aircraft:      aircraft,
		Fixed:         fixed,
		Personal:      personal,
	})
	if err != nil {
		return fmt.Errorf("failed to evaluate the wind of another station: %w", err)
	}
	for _, check := range []struct {
		name   string
		result crosswind.CheckResult
	}{
		{"Crosswind", res.Crosswind},
		{"Tailwind", res.Tailwind},
		{"Surface wind", res.SurfaceWind},
		{"Gust spread", res.GustSpread},
	} {
		switch {
		case check.result.Rating == RatingRed || check.result.ExceedsRed:
			h.word(check.name + " over the red limit")
		case check.result.Rating == RatingAmber || check.result.SubType == SubTypeJudgement:
			h.word(check.name + " over your limit")
		}
	}
	return nil
}

func tafStationNote(
	subject string,
	station otherReport,
	issued *time.Time,
	words []string,
	in EvalInput,
) Finding {
	head := "Report of " + station.station.Station.ICAO
	if issued != nil {
		head += ", " + daylight.FormatDisplay(*issued, in.TimeDisplay, nil)
	}
	if isTafStation(station.station) {
		head += ", used for its forecast"
	}
	return otherStationNote(subject, station, issued, head, words)
}

// otherTafNote is tafStationNote for a forecast.
func otherTafNote(subject string, station otherReport, issued *time.Time, words []string, in EvalInput) Finding {
	head := "Forecast of " + station.station.Station.ICAO
	if issued != nil {
		head += ", issued " + daylight.FormatDisplay(*issued, in.TimeDisplay, nil)
	}
	return otherStationNote(subject, station, issued, head, words)
}

func otherStationNote(subject string, station otherReport, issued *time.Time, head string, words []string) Finding {
	noteID := NoteIDTafStationMetar
	values := map[string]any{valKeyStationICAO: station.station.Station.ICAO}
	if issued != nil {
		values[valKeyIssuedAt] = issued.Format(time.RFC3339)
	}
	return Finding{
		ID:       mustUUIDv7(),
		Kind:     KindNote,
		NoteID:   &noteID,
		Subject:  subject,
		Reason:   fmt.Sprintf("%s: %s. Not part of the rating.", head, strings.TrimSpace(joinWords(words))),
		Values:   values,
		InputIDs: []uuid.UUID{station.inputID},
	}
}
