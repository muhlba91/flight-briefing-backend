package briefing

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const hazardFog = "fog"

// namedHazards holds hazards in the order of their first group.
type namedHazards struct {
	names  []string
	groups map[string][]string
}

func (h *namedHazards) add(name, group string) {
	if h.groups == nil {
		h.groups = map[string][]string{}
	}
	if !slices.Contains(h.names, name) {
		h.names = append(h.names, name)
	}
	if !slices.Contains(h.groups[name], group) {
		h.groups[name] = append(h.groups[name], group)
	}
}

func (h *namedHazards) addUnrated(groups []string) {
	for _, group := range groups {
		for _, name := range weather.HazardNames(group) {
			h.add(name, group)
		}
	}
}

// addUnratedFog adds fog which no visibility rates red: without one, or with a higher one from before.
func (h *namedHazards) addUnratedFog(el weather.Elements, redM int) {
	if el.VisibilityM != nil && (*el.VisibilityM < redM || !el.VisibilityUnknown) {
		return
	}
	for _, group := range el.FogGroups() {
		h.add(hazardFog, group)
	}
}

// hazardSource is a report which forecasts hazards shortly after the window.
type hazardSource struct {
	inputID uuid.UUID
	station weather.SelectedStation
	kind    string
	issued  time.Time
}

// reportAfterWindowHazards returns a note with the hazards shortly after the window which no check rates there and
// which the window itself does not name. It changes no rating.
func reportAfterWindowHazards(wctx *aerodromeWeatherContext, in EvalInput) []Finding {
	if len(wctx.afterMetars)+len(wctx.afterTafs) == 0 {
		return nil
	}
	greenMinM := int(math.Round(in.Minima.Data.VisibilityGreenMinKm * metersPerKilometer))
	window := windowHazards(wctx, greenMinM)
	redM := in.Rules.VisibilityLegalRedM()

	var after namedHazards
	var sources []hazardSource
	collect := func(source hazardSource, elements []weather.Elements, showsFog bool) {
		var found namedHazards
		for _, el := range elements {
			found.addUnrated(el.UnratedHazards())
			if showsFog {
				found.addUnratedFog(el, redM)
			}
		}
		added := false
		for _, name := range found.names {
			if slices.Contains(window.names, name) {
				continue
			}
			for _, group := range found.groups[name] {
				after.add(name, group)
			}
			added = true
		}
		if added {
			sources = append(sources, source)
		}
	}
	for _, pm := range wctx.afterMetars {
		collect(hazardSource{pm.inputID, pm.selected, sourceMetar, pm.metar.IssuedAtUTC.UTC()},
			trendElements(pm.eval.OverlappingTrends), metarUse(wctx, pm, rules.CheckVisibility) != metarNote)
	}
	for _, pt := range wctx.afterTafs {
		collect(hazardSource{pt.inputID, pt.selected, sourceTaf, pt.taf.IssuedAtUTC.UTC()},
			tafElements(pt.eval), tafCountsAfter(wctx, pt, rules.CheckVisibility, ""))
	}
	if len(sources) == 0 {
		return nil
	}
	return []Finding{afterWindowNote(wctx.aerodrome.Aerodrome.ICAO, after, sources, in.TimeDisplay)}
}

// windowHazards returns what the reports of the window itself hold. Fog counts only where their checks show it: without
// a visibility or with one below the green limit.
func windowHazards(wctx *aerodromeWeatherContext, greenMinM int) namedHazards {
	var window namedHazards
	addFog := func(el weather.Elements) {
		if el.VisibilityM != nil && *el.VisibilityM >= greenMinM && !el.VisibilityUnknown {
			return
		}
		for _, group := range el.FogGroups() {
			window.add(hazardFog, group)
		}
	}
	for _, pm := range wctx.ratedMetars {
		// the visibility check does not show the fog of a METAR which is only a note
		shown := metarUse(wctx, pm, rules.CheckVisibility) != metarNote
		for _, el := range append([]weather.Elements{pm.metar.Elements}, trendElements(pm.eval.OverlappingTrends)...) {
			window.addUnrated(el.UnratedHazards())
			if shown {
				addFog(el)
			}
		}
		window.addUnrated(pm.metar.RecentHazards())
	}
	for _, pt := range wctx.overlappingTafs {
		// the visibility check does not show the fog of a TAF which the own one takes precedence over
		shown := tafCounts(wctx, pt, rules.CheckVisibility, "")
		for _, el := range tafElements(pt.eval) {
			window.addUnrated(el.UnratedHazards())
			if shown {
				addFog(el)
			}
		}
	}
	return window
}

func trendElements(trends []weather.MetarTrend) []weather.Elements {
	elements := make([]weather.Elements, 0, len(trends))
	for _, trend := range trends {
		elements = append(elements, trend.Elements)
	}
	return elements
}

func tafElements(eval weather.TafEvalResult) []weather.Elements {
	var elements []weather.Elements
	for _, seg := range eval.PrevailingSegments {
		if seg.Before != nil {
			elements = append(elements, *seg.Before)
		}
		elements = append(elements, seg.Elements)
	}
	for _, group := range eval.OverlappingChangeGroups {
		elements = append(elements, group.Elements)
	}
	return elements
}

func afterWindowNote(subject string, hazards namedHazards, sources []hazardSource, timeDisplay string) Finding {
	noteID := NoteIDAfterWindowHazard
	named := make([]string, 0, len(hazards.names))
	for _, name := range hazards.names {
		named = append(named, fmt.Sprintf("%s (%s)", name, strings.Join(hazards.groups[name], ", ")))
	}
	from := make([]string, 0, len(sources))
	inputIDs := make([]uuid.UUID, 0, len(sources))
	for _, source := range sources {
		label := formatSourceLabel(source.station.Station.ICAO, source.kind)
		if source.station.Category != weather.StationCategoryOwn {
			label += fmt.Sprintf(" (%s)", distanceText(source.station.DistanceNM))
		}
		from = append(from, fmt.Sprintf("%s, %s", label, daylight.FormatDisplay(source.issued, timeDisplay, nil)))
		inputIDs = append(inputIDs, source.inputID)
	}
	first := sources[0]
	values := map[string]any{
		valKeyStationICAO: first.station.Station.ICAO,
		valKeyIssuedAt:    first.issued.Format(time.RFC3339),
	}
	if first.station.Category != weather.StationCategoryOwn {
		values[valKeyDistanceNM] = first.station.DistanceNM
	}
	return Finding{
		ID:      mustUUIDv7(),
		Kind:    KindNote,
		NoteID:  &noteID,
		Subject: subject,
		Reason: fmt.Sprintf("Shortly after your window: %s. From %s. Not part of the rating.",
			strings.Join(named, ", "), strings.Join(from, " and ")),
		Values:   values,
		InputIDs: dedupUUIDs(inputIDs),
	}
}
