package weather

import (
	"slices"
	"strings"
)

// UnratedHazards returns the groups with a hazard which no check rates, as reported: hail, ice pellets, volcanic
// ash, dust or sand whirls, squalls, funnel clouds, dust storms, sandstorms and wind shear.
func (e Elements) UnratedHazards() []string {
	var groups []string
	for _, w := range e.Weather {
		if isUnratedHazard(w) {
			groups = append(groups, w.Raw)
		}
	}
	return append(groups, e.WindShear...)
}

// RecentHazards returns the recent weather groups with a hazard, as reported: those of UnratedHazards, thunderstorms
// and freezing precipitation, which the checks rate only while they last.
func (m *Metar) RecentHazards() []string {
	var groups []string
	for _, tok := range m.RecentWeather {
		w, ok := parseWeatherPhenomenon(strings.TrimPrefix(tok, "RE"))
		isFreezing := slices.Contains(w.Descriptors, "FZ") && hasFreezingPrecipCode(w.Precipitation)
		if ok && (isUnratedHazard(w) || isFreezing || slices.Contains(w.Descriptors, "TS")) {
			groups = append(groups, tok)
		}
	}
	return groups
}

func isUnratedHazard(w Phenomenon) bool {
	return slices.ContainsFunc(slices.Concat(w.Precipitation, w.Obscuration, w.Other), func(code string) bool {
		switch code {
		case "GR", "GS", "PL", "VA", "PO", "SQ", "FC", "SS", "DS":
			return true
		default:
			return false
		}
	})
}
