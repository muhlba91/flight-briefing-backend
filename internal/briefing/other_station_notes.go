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
	wordUnreadable     = "unreadable groups"
	wordAfterwards     = calloutAfterWindow + ": "
	closingNotRated    = "not_rated"
	closingHazardsOnly = "hazards_only"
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
	// ratesAfter is set when a report of the station rates thunderstorm or freezing precipitation after the window
	ratesAfter bool
	// caps is set when unreadable groups of the station bar green for a check the own report is not complete for
	caps bool
}

func (n *stationNote) keepLatestIssue(issued time.Time) {
	if issued.After(n.issued) {
		n.issued = issued.UTC()
	}
}

// addUnreadable names unreadable groups, which bar green for each check the own report is not complete for.
func (n *stationNote) addUnreadable(ownComplete func(check string) bool) {
	n.window.word(wordUnreadable)
	n.caps = n.caps || slices.ContainsFunc(weatherCheckCodes(), func(check string) bool { return !ownComplete(check) })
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

// inputByID is the input of an ID, empty without one.
func inputByID(wctx *aerodromeWeatherContext, inputID uuid.UUID) SnapshotInput {
	i := slices.IndexFunc(wctx.inputs, func(in SnapshotInput) bool { return in.ID == inputID })
	if i < 0 {
		return SnapshotInput{}
	}
	return wctx.inputs[i]
}

// inputIssuedAt is the issue time of the input, zero without a readable one.
func inputIssuedAt(wctx *aerodromeWeatherContext, inputID uuid.UUID) time.Time {
	if issued := inputByID(wctx, inputID).IssuedAt; issued != nil {
		return *issued
	}
	return time.Time{}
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
		valKeyConditions:  conditions,
	}
	if !n.issued.IsZero() {
		text += issuedLabel + daylight.FormatDisplay(n.issued, timeDisplay, nil)
		values[valKeyIssuedAt] = n.issued.Format(time.RFC3339)
	}
	reason := fmt.Sprintf("%s: %s.", text, joinWords(listed))
	// with groups which bar green neither sentence would be true
	switch {
	case n.caps:
	case !n.ignored && (n.window.hazard || n.ratesAfter):
		reason += " Only hazards count."
		values[valKeyClosing] = closingHazardsOnly
	default:
		reason += " Not part of the rating."
		values[valKeyClosing] = closingNotRated
	}
	return append(notes, Finding{
		ID:       mustUUIDv7(),
		Kind:     KindNote,
		NoteID:   &noteID,
		Subject:  subject,
		Reason:   reason,
		Values:   values,
		InputIDs: dedupUUIDs(n.inputIDs),
	})
}

func distanceText(distanceNM float64) string {
	return fmt.Sprintf("%.0f NM", distanceNM)
}

// addDangerous adds the dangerous weather of the conditions: thunderstorm, CB, freezing precipitation and every
// hazard without a check, except runway wind shear.
func addDangerous(h *reportHazards, el weather.Elements) {
	switch {
	case el.HasTS:
		h.danger(wordThunderstorm)
	case el.HasCB:
		h.danger("CB")
	}
	if el.HasVCTS {
		h.danger("VCTS")
	}
	if el.HasFreezingPrecip {
		h.danger(wordFreezingPrecip)
	}
	for _, group := range el.UnratedHazards() {
		if !isRunwayShear(group) {
			h.danger(group)
		}
	}
}

func addDangerousRecent(h *reportHazards, m *weather.Metar) {
	for _, group := range slices.Concat(m.RecentRatedHazards(), m.RecentHazards()) {
		h.danger(group)
	}
}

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

func otherMetarNotes(wctx *aerodromeWeatherContext, in EvalInput) ([]*stationNote, error) {
	var notes []*stationNote
	// a note on a METAR stands beside an own one which is complete for some check, else the other one rates
	besideOwn := slices.ContainsFunc(weatherCheckCodes(), func(check string) bool {
		return ownMetarComplete(wctx, check)
	})
	for _, report := range wctx.otherMetars {
		n := noteFor(&notes, report)
		n.keepLatestIssue(inputIssuedAt(wctx, report.inputID))
		n.ratesAfter = n.ratesAfter || ratesHazardAfter(wctx, report.inputID)
		if err := n.addMetar(wctx, report, besideOwn, in); err != nil {
			return nil, err
		}
	}
	for _, pm := range wctx.ignoredMetars {
		n := noteFor(&notes, otherReport{inputID: pm.inputID, station: pm.selected})
		n.ignored = true
		n.keepLatestIssue(inputIssuedAt(wctx, pm.inputID))
		addDangerousMetar(&n.window, pm)
	}
	return notes, nil
}

func (n *stationNote) addMetar(
	wctx *aerodromeWeatherContext,
	report otherReport,
	besideOwn bool,
	in EvalInput,
) error {
	dangerOnly := reportsDangerOnly(report.station)
	for _, pm := range wctx.ratedMetars {
		if pm.inputID != report.inputID {
			continue
		}
		if besideOwn {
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
		if besideOwn {
			addDangerousElements(&n.after, trendElements(pm.eval.OverlappingTrends))
		}
		if dangerOnly {
			continue
		}
		if err := addLeftOutAfter(&n.after, wctx, pm, in); err != nil {
			return err
		}
	}
	// what cannot be read sets no cap for the checks the own METAR is complete for
	if report.unread && besideOwn && !dangerOnly {
		n.addUnreadable(func(check string) bool { return ownMetarComplete(wctx, check) })
	}
	return nil
}

func otherTafNotes(wctx *aerodromeWeatherContext, in EvalInput) ([]*stationNote, error) {
	besideOwn := slices.ContainsFunc(weatherCheckCodes(), func(check string) bool {
		return ownTafComplete(wctx, check)
	})
	if !besideOwn {
		return nil, nil
	}
	var notes []*stationNote
	for _, report := range wctx.otherTafs {
		input := inputByID(wctx, report.inputID)
		// a TAF before the newest one which is missing says nothing
		if input.replaced && input.Status != InputStatusOK {
			continue
		}
		// one from the future is not the latest issue, and is cited only for what the note takes from it
		future := input.replaced && isIssuedInFuture(inputIssuedAt(wctx, report.inputID),
			judgedAt(input.CarriedOver, input.FetchedAt, in.NowUTC))
		n := noteFor(&notes, report)
		if !future {
			n.keepLatestIssue(inputIssuedAt(wctx, report.inputID))
		}
		n.ratesAfter = n.ratesAfter || ratesHazardAfter(wctx, report.inputID)
		words := len(n.window.words) + len(n.after.words)
		if err := n.addTaf(wctx, report, in); err != nil {
			return nil, err
		}
		if future && words == len(n.window.words)+len(n.after.words) {
			n.inputIDs = n.inputIDs[:len(n.inputIDs)-1]
		}
	}
	return notes, nil
}

func (n *stationNote) addTaf(wctx *aerodromeWeatherContext, report otherReport, in EvalInput) error {
	dangerOnly := reportsDangerOnly(report.station)
	for _, pt := range wctx.overlappingTafs {
		if pt.inputID != report.inputID {
			continue
		}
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
		addDangerousElements(&n.after, tafElements(pt.eval))
		if dangerOnly {
			continue
		}
		if err := addLeftOutTafAfter(&n.after, wctx, pt, in); err != nil {
			return err
		}
	}
	// what cannot be read sets no cap for the checks the own TAF is complete for, nor for a spread from the own METAR
	if report.unread && !dangerOnly {
		n.addUnreadable(func(check string) bool {
			spreadFromOwn := check == rules.CheckDewpointSpread && ownMetarComplete(wctx, check)
			return ownTafComplete(wctx, check) || spreadFromOwn
		})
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
	// of a METAR which still worsens beside the own one, only what rates there is left to the check
	leftOut := func(check string) bool { return metarUse(wctx, pm, check) >= metarWorsensRated }
	rates := func(check string) bool { return metarUse(wctx, pm, check) == metarWorsensRated }

	for _, el := range append([]weather.Elements{pm.metar.Elements}, trendElements(pm.eval.OverlappingTrends)...) {
		addLeftOutElements(h, wctx, pm.selected, el, leftOut, rates, in)
	}
	if leftOut(rules.CheckSurfaceWind) {
		addUnreadableWind(h, append(trendWinds(pm), pm.metar.Elements.Wind)...)
	}
	if leftOut(rules.CheckSurfaceWind) && !rates(rules.CheckSurfaceWind) {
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

func addLeftOutAfter(h *reportHazards, wctx *aerodromeWeatherContext, pm preparedMetar, in EvalInput) error {
	leftOut := func(check string) bool { return metarUse(wctx, pm, check) >= metarWorsensRated }
	rates := func(check string) bool { return metarUse(wctx, pm, check) == metarWorsensRated }

	for _, el := range trendElements(pm.eval.OverlappingTrends) {
		addLeftOutElements(h, wctx, pm.selected, el, leftOut, rates, in)
	}
	if !leftOut(rules.CheckSurfaceWind) {
		return nil
	}
	addUnreadableWind(h, trendWinds(pm)...)
	if rates(rules.CheckSurfaceWind) {
		return nil
	}
	return addWindsOverLimit(h, wctx, afterMetarTrendWinds(pm), in)
}

// noneRates is for a TAF, of which nothing left out rates.
func noneRates(string) bool { return false }

// addLeftOutElements adds what the conditions of one part of a report say for the checks which leave it out.
func addLeftOutElements(
	h *reportHazards,
	wctx *aerodromeWeatherContext,
	station weather.SelectedStation,
	el weather.Elements,
	leftOut, rates func(check string) bool,
	in EvalInput,
) {
	if leftOut(rules.CheckVisibility) {
		addLeftOutVisibility(h, el, rates(rules.CheckVisibility), in)
	}
	if leftOut(rules.CheckCeiling) {
		elevations := [2]int{station.Station.ElevationFt, wctx.aerodrome.Aerodrome.ElevationFt}
		addLeftOutCeiling(h, el, elevations, rates(rules.CheckCeiling), in)
	}
	if leftOut(rules.CheckThunderstorm) && el.WeatherUnknown {
		h.word("present weather not reported")
	}
	if leftOut(rules.CheckSurfaceWind) {
		addRunwayShear(h, el)
	}
}

func addLeftOutTaf(h *reportHazards, wctx *aerodromeWeatherContext, pt preparedTaf, in EvalInput) error {
	leftOut := func(check string) bool { return !tafCounts(wctx, pt, check, "") }

	for _, el := range tafElements(pt.eval) {
		addLeftOutElements(h, wctx, pt.selected, el, leftOut, noneRates, in)
	}
	if !leftOut(rules.CheckSurfaceWind) {
		return nil
	}
	addUnreadableWind(h, tafWinds(pt.eval)...)
	return addWindsOverLimit(h, wctx, extractTafWindInputs(pt, wctx.aerodrome), in)
}

func addLeftOutTafAfter(h *reportHazards, wctx *aerodromeWeatherContext, pt preparedTaf, in EvalInput) error {
	leftOut := func(check string) bool { return !tafCountsAfter(wctx, pt, check, "") }

	for _, el := range tafElements(pt.eval) {
		addLeftOutElements(h, wctx, pt.selected, el, leftOut, noneRates, in)
	}
	if !leftOut(rules.CheckSurfaceWind) {
		return nil
	}
	addUnreadableWind(h, tafWinds(pt.eval)...)
	return addWindsOverLimit(h, wctx, afterTafWinds(pt, wctx), in)
}

func addUnreadableWind(h *reportHazards, winds ...*weather.Wind) {
	if slices.ContainsFunc(winds, func(w *weather.Wind) bool { return !isFullWind(w) }) {
		h.word("wind not readable")
	}
}

func trendWinds(pm preparedMetar) []*weather.Wind {
	winds := make([]*weather.Wind, 0, len(pm.eval.TrendWinds))
	for i := range pm.eval.TrendWinds {
		winds = append(winds, &pm.eval.TrendWinds[i].Wind)
	}
	return winds
}

func tafWinds(eval weather.TafEvalResult) []*weather.Wind {
	var winds []*weather.Wind
	for _, seg := range eval.PrevailingSegments {
		if seg.Before != nil {
			winds = append(winds, seg.Before.Wind)
		}
		winds = append(winds, seg.Elements.Wind)
	}
	for _, g := range eval.OverlappingChangeGroups {
		if g.HasWind {
			winds = append(winds, g.Elements.Wind)
		}
	}
	return winds
}

func addRunwayShear(h *reportHazards, el weather.Elements) {
	for _, group := range el.UnratedHazards() {
		if isRunwayShear(group) {
			h.word(group)
		}
	}
}

// addLeftOutCeiling names a cloud base which cannot be read, and a low one unless it rates.
func addLeftOutCeiling(h *reportHazards, el weather.Elements, elevations [2]int, rates bool, in EvalInput) {
	if el.CeilingUnknown {
		h.word("cloud base not readable")
	}
	if el.CeilingFtAGL == nil || rates {
		return
	}
	ceiling := max(0, weather.AdjustCeilingForElevation(*el.CeilingFtAGL, elevations[0], elevations[1]))
	if ceiling < in.Minima.Data.CeilingAALGreenMinFt {
		h.word(fmt.Sprintf("Ceiling %d ft", ceiling))
	}
}

// addLeftOutVisibility names a low visibility, fog and other obscurations where no good visibility is given, and
// precipitation. A low visibility which rates is not named.
func addLeftOutVisibility(h *reportHazards, el weather.Elements, rates bool, in EvalInput) {
	if el.VisibilityUnknown {
		h.word("visibility not readable")
	}
	minimum := int(math.Round(in.Minima.Data.VisibilityGreenMinKm * metersPerKilometer))
	low := el.VisibilityM != nil && *el.VisibilityM < minimum
	if low && !rates {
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

func addWindsOverLimit(
	h *reportHazards,
	wctx *aerodromeWeatherContext,
	cases []crosswind.WindInput,
	in EvalInput,
) error {
	checks, err := evaluateNoteWinds(wctx, cases, in)
	if err != nil {
		return err
	}
	for _, check := range checks {
		switch {
		case check.result.Rating == RatingRed || check.result.ExceedsRed:
			h.word(check.name + " over the red limit")
		case check.result.Rating == RatingAmber || check.result.SubType == SubTypeJudgement:
			h.word(check.name + " over your limit")
		}
	}
	return nil
}
