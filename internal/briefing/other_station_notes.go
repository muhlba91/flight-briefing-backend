package briefing

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	wordUnreadable = "unreadable groups"
	wordAfterwards = "after the window: "
)

// stationNote gathers what the reports of one other station and kind say for its note.
type stationNote struct {
	station weather.SelectedStation
	// window and after are the conditions within the window and shortly after it
	window, after reportHazards
	inputIDs      []uuid.UUID
	// issued is the latest issue time, zero without a readable one
	issued time.Time
	// ignored is set when the METAR of the station does not count here at all
	ignored bool
}

func (n *stationNote) issuedAt(issued time.Time) {
	if issued.After(n.issued) {
		n.issued = issued.UTC()
	}
}

// reportsDangerOnly reports whether the station is so far away that only its dangerous weather is noted.
func reportsDangerOnly(st weather.SelectedStation) bool {
	return st.Category == weather.StationCategoryDistantProxy
}

// reportOtherStations gives one note for each other station and kind of report, with what it says and no check rates,
// as the report of the aerodrome itself is complete for it, and with its dangerous weather.
func reportOtherStations(wctx *aerodromeWeatherContext, in EvalInput) ([]Finding, error) {
	metars, err := otherMetarNotes(wctx, in)
	if err != nil {
		return nil, err
	}
	tafs, err := otherTafNotes(wctx, in)
	if err != nil {
		return nil, err
	}
	subject := wctx.aerodrome.Aerodrome.ICAO
	var notes []Finding
	for _, n := range metars {
		notes = n.appendTo(notes, subject, NoteIDOtherStationReport, "Report", ", ", in.TimeDisplay)
	}
	for _, n := range tafs {
		notes = n.appendTo(notes, subject, NoteIDOtherStationForecast, "Forecast", ", issued ", in.TimeDisplay)
	}
	return notes, nil
}

// noteFor returns the note of the station of a report, a new one for its first report.
func noteFor(notes *[]*stationNote, report otherReport) *stationNote {
	icao := report.station.Station.ICAO
	i := slices.IndexFunc(*notes, func(n *stationNote) bool { return n.station.Station.ICAO == icao })
	if i < 0 {
		i = len(*notes)
		*notes = append(*notes, &stationNote{station: report.station})
	}
	(*notes)[i].inputIDs = append((*notes)[i].inputIDs, report.inputID)
	return (*notes)[i]
}

// appendTo appends the note to notes, unless the station has nothing to say.
func (n *stationNote) appendTo(
	notes []Finding,
	subject, noteID, head, issuedLabel, timeDisplay string,
) []Finding {
	conditions := slices.Clone(n.window.words)
	listed := slices.Clone(n.window.words)
	for _, word := range n.after.words {
		if slices.Contains(n.window.words, word) {
			continue
		}
		word = lowerStart(word)
		conditions = append(conditions, wordAfterwards+word)
		if len(listed) == len(n.window.words) {
			word = wordAfterwards + word
		}
		listed = append(listed, word)
	}
	if len(listed) == 0 {
		return notes
	}
	icao := n.station.Station.ICAO
	text := fmt.Sprintf("%s of %s (%s)", head, icao, distanceText(n.station.DistanceNM))
	values := map[string]any{
		valKeyStationICAO: icao,
		valKeyDistanceNM:  n.station.DistanceNM,
		valKeyElevDiffFt:  n.station.ElevDiffFt,
		"conditions":      conditions,
	}
	if !n.issued.IsZero() {
		text += issuedLabel + daylight.FormatDisplay(n.issued, timeDisplay, nil)
		values[valKeyIssuedAt] = n.issued.Format(time.RFC3339)
	}
	sentence := "Not part of the rating."
	// what lies only after the window neither rates nor bars green
	if !n.ignored && n.window.hazard {
		sentence = "Only hazards count."
	}
	return append(notes, Finding{
		ID:       mustUUIDv7(),
		Kind:     KindNote,
		NoteID:   &noteID,
		Subject:  subject,
		Reason:   fmt.Sprintf("%s: %s. %s", text, joinWords(listed), sentence),
		Values:   values,
		InputIDs: n.inputIDs,
	})
}

// distanceText writes the distance of a station for a note.
func distanceText(distanceNM float64) string {
	return fmt.Sprintf("%.0f NM", distanceNM)
}

// addDangerous adds the dangerous weather of the conditions: thunderstorm, CB, freezing precipitation and every
// hazard without a check, except runway wind shear.
func addDangerous(h *reportHazards, el weather.Elements) {
	switch {
	case el.HasTS:
		h.danger("Thunderstorm")
	case el.HasCB:
		h.danger("CB")
	}
	if el.HasVCTS {
		h.danger("VCTS")
	}
	if el.HasFreezingPrecip {
		h.danger("Freezing precipitation")
	}
	for _, group := range el.UnratedHazards() {
		if !isRunwayShear(group) {
			h.danger(group)
		}
	}
}

// addDangerousRecent adds the dangerous weather which a METAR reports as recent.
func addDangerousRecent(h *reportHazards, m *weather.Metar) {
	for _, group := range slices.Concat(m.RecentRatedHazards(), m.RecentHazards()) {
		h.danger(group)
	}
}

// addDangerousMetar adds the dangerous weather of a METAR, what it reports as recent and its trends over the window.
func addDangerousMetar(h *reportHazards, pm preparedMetar) {
	addDangerousRecent(h, pm.metar)
	addDangerous(h, pm.metar.Elements)
	addDangerousElements(h, trendElements(pm.eval.OverlappingTrends))
}

func addDangerousElements(h *reportHazards, elements []weather.Elements) {
	for _, el := range elements {
		addDangerous(h, el)
	}
}

// otherMetarNotes gathers the notes of the METARs of other stations, also of those which are ignored.
func otherMetarNotes(wctx *aerodromeWeatherContext, in EvalInput) ([]*stationNote, error) {
	var notes []*stationNote
	// while no check is complete from the own METAR, that of another station rates its dangerous weather
	under := slices.ContainsFunc(weatherCheckCodes(), func(check string) bool {
		return ownMetarComplete(wctx, check)
	})
	for _, report := range wctx.otherMetars {
		if err := noteFor(&notes, report).addMetar(wctx, report, under, in); err != nil {
			return nil, err
		}
	}
	for _, pm := range wctx.ignoredMetars {
		n := noteFor(&notes, otherReport{inputID: pm.inputID, station: pm.selected})
		n.ignored = true
		n.issuedAt(pm.metar.IssuedAtUTC)
		addDangerousMetar(&n.window, pm)
	}
	return notes, nil
}

// addMetar adds what one METAR of the station says.
func (n *stationNote) addMetar(
	wctx *aerodromeWeatherContext,
	report otherReport,
	under bool,
	in EvalInput,
) error {
	dangerOnly := reportsDangerOnly(report.station)
	for _, pm := range wctx.ratedMetars {
		if pm.inputID != report.inputID {
			continue
		}
		n.issuedAt(pm.metar.IssuedAtUTC)
		if under {
			addDangerousMetar(&n.window, pm)
		}
		if dangerOnly {
			continue
		}
		if err := addLeftOut(&n.window, wctx, pm, in); err != nil {
			return err
		}
	}
	for _, pm := range wctx.afterMetars {
		if pm.inputID != report.inputID {
			continue
		}
		if under {
			addDangerousElements(&n.after, trendElements(pm.eval.OverlappingTrends))
		}
		if dangerOnly {
			continue
		}
		if err := addLeftOutAfter(&n.after, wctx, pm, in); err != nil {
			return err
		}
	}
	// what cannot be read sets no cap while the own METAR is complete
	if report.unread && under && !dangerOnly {
		n.window.word(wordUnreadable)
	}
	return nil
}

// otherTafNotes gathers the notes of the TAFs of other stations.
func otherTafNotes(wctx *aerodromeWeatherContext, in EvalInput) ([]*stationNote, error) {
	under := slices.ContainsFunc(weatherCheckCodes(), func(check string) bool {
		return ownTafComplete(wctx, check)
	})
	if !under {
		return nil, nil
	}
	var notes []*stationNote
	for _, report := range wctx.otherTafs {
		if err := noteFor(&notes, report).addTaf(wctx, report, in); err != nil {
			return nil, err
		}
	}
	return notes, nil
}

// addTaf adds what one TAF of the station says.
func (n *stationNote) addTaf(wctx *aerodromeWeatherContext, report otherReport, in EvalInput) error {
	dangerOnly := reportsDangerOnly(report.station)
	for _, pt := range wctx.overlappingTafs {
		if pt.inputID != report.inputID {
			continue
		}
		n.issuedAt(pt.taf.IssuedAtUTC)
		addDangerousElements(&n.window, tafElements(pt.eval))
		if dangerOnly {
			continue
		}
		if err := addLeftOutTaf(&n.window, wctx, pt, in); err != nil {
			return err
		}
	}
	for _, pt := range wctx.afterTafs {
		if pt.inputID != report.inputID {
			continue
		}
		n.issuedAt(pt.taf.IssuedAtUTC)
		addDangerousElements(&n.after, tafElements(pt.eval))
		if dangerOnly {
			continue
		}
		if err := addLeftOutTafAfter(&n.after, wctx, pt, in); err != nil {
			return err
		}
	}
	// what cannot be read sets no cap while the own TAF is complete
	if report.unread && !dangerOnly {
		n.window.word(wordUnreadable)
	}
	return nil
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

// addLeftOutAfter adds what the trends of a METAR say shortly after the window.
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
			h.word(fogWord(el))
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

// fogWord names the fog of the conditions, as freezing fog where they report it.
func fogWord(el weather.Elements) string {
	freezing := slices.ContainsFunc(el.Weather, func(w weather.Phenomenon) bool {
		return w.Intensity != "VC" && slices.Contains(w.Descriptors, "FZ") && slices.Contains(w.Obscuration, "FG")
	})
	if freezing {
		return "Freezing fog"
	}
	return "Fog"
}

func addObscurations(h *reportHazards, el weather.Elements) {
	if len(el.FogGroups()) > 0 {
		h.word(fogWord(el))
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
