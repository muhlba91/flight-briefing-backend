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

// RecentHazards returns the recent weather groups with a hazard of UnratedHazards, as reported.
func (m *Metar) RecentHazards() []string {
	var groups []string
	for _, tok := range m.RecentWeather {
		if w, ok := parseRecentWeather(tok); ok && isUnratedHazard(w) {
			groups = append(groups, tok)
		}
	}
	return groups
}

// RecentRatedHazards returns the recent weather groups with a thunderstorm or freezing precipitation, as reported.
func (m *Metar) RecentRatedHazards() []string {
	var groups []string
	for _, tok := range m.RecentWeather {
		if w, ok := parseRecentWeather(tok); ok && (isThunderstorm(w) || isFreezingPrecip(w)) {
			groups = append(groups, tok)
		}
	}
	return groups
}

// hasRecentWeather reports whether a recent weather group of the report matches.
func (m *Metar) hasRecentWeather(match func(Phenomenon) bool) bool {
	return slices.ContainsFunc(m.RecentWeather, func(tok string) bool {
		w, ok := parseRecentWeather(tok)
		return ok && match(w)
	})
}

func parseRecentWeather(tok string) (Phenomenon, bool) {
	return parseWeatherPhenomenon(strings.TrimPrefix(tok, "RE"))
}

func isThunderstorm(w Phenomenon) bool {
	return slices.Contains(w.Descriptors, "TS")
}

func isFreezingPrecip(w Phenomenon) bool {
	return slices.Contains(w.Descriptors, "FZ") && hasFreezingPrecipCode(w.Precipitation)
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
