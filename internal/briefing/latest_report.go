package briefing

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// readMetar is a METAR of a station which was read: current or stale, whether it rates or not.
type readMetar struct {
	inputID uuid.UUID
	station weather.SelectedStation
	issued  time.Time
	// reports are the chosen METAR and the further ones of its issue time
	reports []*weather.Metar
	stale   bool
}

// reportHazards are the conditions and hazards of reports, in words for a note and as reported groups.
type reportHazards struct {
	words  []string
	groups []string
	// hazard is set when the words name one which rates or bars green
	hazard bool
}

func (h *reportHazards) danger(word string) {
	h.word(word)
	h.hazard = true
}

func (h *reportHazards) word(word string) {
	if !slices.Contains(h.words, word) {
		h.words = append(h.words, word)
	}
}

func (h *reportHazards) group(groups ...string) {
	for _, group := range groups {
		if !slices.Contains(h.groups, group) {
			h.groups = append(h.groups, group)
		}
	}
}

// reportUnratedMetars tells the pilot what the METARs say which do not count: one note for each which is context
// only, and the groups in the unchecked item of a stale one. Neither changes a rating.
func reportUnratedMetars(wctx *aerodromeWeatherContext, in EvalInput) ([]Finding, error) {
	var notes []Finding
	for _, m := range wctx.unratedMetars {
		var hazards reportHazards
		for _, report := range m.reports {
			// of a distant proxy only its dangerous weather is worth a note
			if reportsDangerOnly(m.station) {
				addDangerousRecent(&hazards, report)
				addDangerous(&hazards, report.Elements)
				continue
			}
			if err := addReportHazards(&hazards, wctx, m, report, in); err != nil {
				return nil, err
			}
		}
		if len(hazards.words) == 0 {
			continue
		}
		icao := m.station.Station.ICAO
		if m.stale {
			nameStaleHazards(wctx, icao, in.NowUTC.Sub(m.issued), hazards.groups)
			continue
		}
		notes = append(notes, latestReportNote(wctx.aerodrome.Aerodrome.ICAO, m, hazards.words, in.TimeDisplay))
	}
	return notes, nil
}

func latestReportNote(subject string, m readMetar, words []string, timeDisplay string) Finding {
	noteID := NoteIDLatestReport
	icao := m.station.Station.ICAO
	text := joinWords(words)
	from := icao
	values := map[string]any{
		valKeyStationICAO: icao,
		valKeyIssuedAt:    m.issued.Format(time.RFC3339),
	}
	if m.station.Category != weather.StationCategoryOwn {
		from = fmt.Sprintf("%s (%s)", icao, distanceText(m.station.DistanceNM))
		values[valKeyDistanceNM] = m.station.DistanceNM
	}
	return Finding{
		ID:      mustUUIDv7(),
		Kind:    KindNote,
		NoteID:  &noteID,
		Subject: subject,
		Reason: fmt.Sprintf("Latest report from %s, %s. %s. Not part of the rating.",
			from, daylight.FormatDisplay(m.issued, timeDisplay, nil), text),
		Values:   values,
		InputIDs: []uuid.UUID{m.inputID},
	}
}

// joinWords lists words as one sentence, in which only the first one keeps its capital. Report groups stay as they
// are.
func joinWords(words []string) string {
	listed := slices.Clone(words)
	for i := 1; i < len(listed); i++ {
		listed[i] = lowerStart(listed[i])
	}
	return strings.Join(listed, ", ")
}

// lowerStart writes a word which starts a sentence as one within it.
func lowerStart(word string) string {
	if r := []rune(word); len(r) > 1 && unicode.IsUpper(r[0]) && unicode.IsLower(r[1]) {
		return string(unicode.ToLower(r[0])) + string(r[1:])
	}
	return word
}

// keepStaleMetar remembers a stale METAR of the aerodrome itself, whose hazards are named with its unchecked item.
func keepStaleMetar(wctx *aerodromeWeatherContext, m readMetar) {
	if m.station.Category == weather.StationCategoryOwn {
		m.stale = true
		wctx.unratedMetars = append(wctx.unratedMetars, m)
	}
}

func nameStaleHazards(wctx *aerodromeWeatherContext, icao string, age time.Duration, groups []string) {
	item := icao + " " + strings.ToUpper(sourceMetar)
	for i := range wctx.notChecked {
		if wctx.notChecked[i].Item == item && wctx.notChecked[i].Reason == ReasonStale {
			wctx.notChecked[i].Item = fmt.Sprintf(
				"%s %d min old, reported %s", item, int(age.Minutes()), strings.Join(groups, " "))
		}
	}
}

// addReportHazards adds what one METAR observed which would rate red, and its hazards without a check. Its trends
// are forecasts and are left out.
func addReportHazards(
	h *reportHazards,
	wctx *aerodromeWeatherContext,
	m readMetar,
	report *weather.Metar,
	in EvalInput,
) error {
	el := report.Elements
	wind, err := redWinds(wctx, m, el.Wind, in)
	if err != nil {
		return err
	}
	if len(wind) > 0 {
		h.group(windGroup(el.Wind))
	}

	lowVisibility := el.VisibilityM != nil && *el.VisibilityM < in.Rules.VisibilityLegalRedM()
	if lowVisibility {
		if len(el.FogGroups()) > 0 {
			h.word("Fog")
		} else {
			h.word(fmt.Sprintf("Visibility %.1f km", float64(*el.VisibilityM)/metersPerKilometer))
		}
		h.group(fmt.Sprintf("%04d", *el.VisibilityM))
	}
	for _, w := range el.Weather {
		thunderstorm := w.Intensity != "VC" && slices.Contains(w.Descriptors, "TS")
		freezing := el.HasFreezingPrecip && slices.Contains(w.Descriptors, "FZ") && len(w.Precipitation) > 0
		vicinity := el.HasVCTS && w.Intensity == "VC" && slices.Contains(w.Descriptors, "TS")
		fog := lowVisibility && slices.Contains(el.FogGroups(), w.Raw)
		if thunderstorm || vicinity || freezing || fog || slices.Contains(el.UnratedHazards(), w.Raw) {
			h.group(w.Raw)
		}
	}
	addCloudHazards(h, wctx, m, el, in)

	addConvectionWords(h, el)
	for _, name := range wind {
		h.word(name + " over the red limit")
	}
	for _, group := range slices.Concat(el.UnratedHazards(), report.RecentRatedHazards(), report.RecentHazards()) {
		h.word(group)
		h.group(group)
	}
	return nil
}

func addConvectionWords(h *reportHazards, el weather.Elements) {
	if el.HasTS {
		h.word(wordThunderstorm)
	} else if el.HasCB {
		h.word("CB")
	}
	if el.HasVCTS {
		h.word("VCTS")
	}
	if el.HasFreezingPrecip {
		h.word(wordFreezingPrecip)
	}
}

func addCloudHazards(
	h *reportHazards,
	wctx *aerodromeWeatherContext,
	m readMetar,
	el weather.Elements,
	in EvalInput,
) {
	lowCeiling := false
	if el.CeilingFtAGL != nil {
		ceiling := *el.CeilingFtAGL
		if m.station.Category != weather.StationCategoryOwn {
			// a station far below the field can put the cloud under it
			ceiling = max(0, weather.AdjustCeilingForElevation(
				ceiling, m.station.Station.ElevationFt, wctx.aerodrome.Aerodrome.ElevationFt))
		}
		if lowCeiling = ceiling < in.Rules.CeilingLegalRedFt(); lowCeiling {
			h.word(fmt.Sprintf("Ceiling %d ft", ceiling))
		}
	}
	for _, layer := range el.Clouds {
		convective := layer.ConvectiveType == "CB"
		isCeiling := lowCeiling && layer.BaseFtAGL != nil && *layer.BaseFtAGL == *el.CeilingFtAGL
		if !convective && !isCeiling {
			continue
		}
		// a cumulonimbus is also reported without a base
		base := "///"
		if layer.BaseFtAGL != nil {
			base = fmt.Sprintf("%03d", *layer.BaseFtAGL/cloudBaseDivisor)
		}
		h.group(layer.Cover + base + layer.ConvectiveType)
	}
}

// namedWindCheck is the result of one wind check with its name for a note.
type namedWindCheck struct {
	name   string
	result crosswind.CheckResult
}

// evaluateNoteWinds rates winds which a note names, one result for each wind check, and none without a wind.
func evaluateNoteWinds(
	wctx *aerodromeWeatherContext,
	cases []crosswind.WindInput,
	in EvalInput,
) ([]namedWindCheck, error) {
	if len(cases) == 0 {
		return nil, nil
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
		return nil, fmt.Errorf("failed to evaluate the wind of a note: %w", err)
	}
	return []namedWindCheck{
		{"Crosswind", res.Crosswind},
		{"Tailwind", res.Tailwind},
		{"Surface wind", res.SurfaceWind},
		{"Gust spread", res.GustSpread},
	}, nil
}

// redWinds returns the names of the wind checks which the observed wind alone would rate over a red limit.
func redWinds(wctx *aerodromeWeatherContext, m readMetar, wind *weather.Wind, in EvalInput) ([]string, error) {
	if wind == nil {
		return nil, nil
	}
	checks, err := evaluateNoteWinds(wctx, []crosswind.WindInput{packGroupWindInput(
		wind, m.station.Station.ICAO, m.station.Category, crosswind.SourceMetar, m.issued, nil,
	)}, in)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, check := range checks {
		if check.result.Rating == RatingRed || check.result.ExceedsRed {
			names = append(names, check.name)
		}
	}
	return names, nil
}

// windGroup writes a wind as a METAR group in knots.
func windGroup(w *weather.Wind) string {
	direction := "VRB"
	switch {
	case w.DirectionUnknown:
		direction = "///"
	case w.DirectionDeg != nil:
		direction = fmt.Sprintf("%03d", *w.DirectionDeg)
	}
	var group strings.Builder
	group.WriteString(direction)
	switch {
	case w.SpeedUnknown:
		group.WriteString("//")
	case w.SpeedKt != nil:
		fmt.Fprintf(&group, "%02.0f", *w.SpeedKt)
	}
	if w.GustKt != nil {
		fmt.Fprintf(&group, "G%02.0f", *w.GustKt)
	}
	group.WriteString("KT")
	ranges := w.ExtraVarRanges
	if w.VarFromDeg != nil && w.VarToDeg != nil {
		ranges = append([][2]int{{*w.VarFromDeg, *w.VarToDeg}}, ranges...)
	}
	for _, r := range ranges {
		fmt.Fprintf(&group, " %03dV%03d", r[0], r[1])
	}
	return group.String()
}
