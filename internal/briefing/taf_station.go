package briefing

import (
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

// tafStationMetar is the METAR answer of a station which is pinned for its TAF, while it counts for the rating.
type tafStationMetar struct {
	inputID uuid.UUID
	station weather.SelectedStation
	// unread is set when a part of the answer cannot be read or trusted
	unread bool
}

// processTafStationMetar processes the METAR of a station pinned for its TAF. What cannot be read of it bars green
// only for the checks which the METAR of the aerodrome itself does not cover, so it is kept apart.
func processTafStationMetar(
	wctx *aerodromeWeatherContext,
	sr StationReportInput,
	ad AerodromeEvalInput,
	nowUTC time.Time,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	unknown, failed := wctx.hasUnknownTokens, wctx.failedCapReason
	wctx.hasUnknownTokens, wctx.failedCapReason = false, ""
	inputID := processStationMetar(wctx, sr, ad, nowUTC, mode, thresholds)

	reason := wctx.failedCapReason
	unknownGroup := slices.ContainsFunc(wctx.ratedMetars, func(pm preparedMetar) bool {
		return pm.inputID == inputID && pm.hasUnknownToks
	})
	if wctx.hasUnknownTokens || unknownGroup {
		reason = capReasonUnknownGroup
	}
	wctx.hasUnknownTokens, wctx.failedCapReason = unknown, failed
	if wctx.tafStationCapReason == "" {
		wctx.tafStationCapReason = reason
	}
	if stationMetarUse(ad.Role, sr.Selected, mode) != metarNote {
		wctx.tafStations = append(wctx.tafStations, tafStationMetar{
			inputID: inputID, station: sr.Selected, unread: reason != "",
		})
	}
}

// gapCapReason says why a green check is not to be trusted, or is empty.
func (wctx *aerodromeWeatherContext) gapCapReason(check string) string {
	if wctx.weatherGapCapReason != "" || ownMetarComplete(wctx, check) {
		return wctx.weatherGapCapReason
	}
	return wctx.tafStationCapReason
}

// setViaStation names the station pinned for its TAF which decides a finding, with its distance and elevation
// difference. The reason does not change.
func setViaStation(f *Finding, wctx *aerodromeWeatherContext, icao string) {
	// a later pass can give the check to another station, while the values still name the one of the window. Without
	// via_station, an elevation difference is one of the check itself and stays.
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

// reportTafStationMetars gives one note for each station pinned for its TAF, with what its METAR says and no check
// rates, as the METAR of the aerodrome itself is complete for it.
func reportTafStationMetars(wctx *aerodromeWeatherContext, in EvalInput) ([]Finding, error) {
	var notes []Finding
	for _, station := range wctx.tafStations {
		var words reportHazards
		var issued *time.Time
		for _, pm := range wctx.ratedMetars {
			if pm.inputID != station.inputID {
				continue
			}
			at := pm.metar.IssuedAtUTC.UTC()
			issued = &at
			if err := addLeftOut(&words, wctx, pm, in); err != nil {
				return nil, err
			}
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

func weatherCheckCodes() []string {
	return []string{
		rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm, rules.CheckFreezingPrecip,
		rules.CheckDewpointSpread, rules.CheckSurfaceWind,
	}
}

// addLeftOut adds what a METAR and its trends over the window say which would not rate green, for each check which
// leaves it out.
func addLeftOut(h *reportHazards, wctx *aerodromeWeatherContext, pm preparedMetar, in EvalInput) error {
	leftOut := func(check string) bool { return metarUse(wctx, pm, check) >= metarWorsensHazards }

	for _, el := range append([]weather.Elements{pm.metar.Elements}, trendElements(pm.eval.OverlappingTrends)...) {
		if leftOut(rules.CheckVisibility) {
			addLeftOutVisibility(h, el, in)
		}
		if leftOut(rules.CheckCeiling) {
			addLeftOutCeiling(h, el, pm.selected.Station.ElevationFt, wctx.aerodrome.Aerodrome.ElevationFt, in)
		}
		if leftOut(rules.CheckThunderstorm) && el.WeatherUnknown {
			h.word("present weather not reported")
		}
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
		return fmt.Errorf("failed to evaluate the wind of a TAF station: %w", err)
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
	station tafStationMetar,
	issued *time.Time,
	words []string,
	in EvalInput,
) Finding {
	noteID := NoteIDTafStationMetar
	icao := station.station.Station.ICAO
	head := "Report of " + icao
	values := map[string]any{valKeyStationICAO: icao}
	if issued != nil {
		head += ", " + daylight.FormatDisplay(*issued, in.TimeDisplay, nil)
		values[valKeyIssuedAt] = issued.Format(time.RFC3339)
	}
	text := strings.TrimSpace(joinWords(words))
	return Finding{
		ID:       mustUUIDv7(),
		Kind:     KindNote,
		NoteID:   &noteID,
		Subject:  subject,
		Reason:   fmt.Sprintf("%s, used for its forecast: %s. Not part of the rating.", head, text),
		Values:   values,
		InputIDs: []uuid.UUID{station.inputID},
	}
}
