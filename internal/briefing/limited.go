package briefing

import (
	"fmt"
	"slices"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// What keeps a degraded check from a rating, as the input summary names it.
const (
	limitUnreadableGroup = "an unreadable group"
	limitUnratedGroup    = "an unrated group"
)

// markLimitedChecks names for each degraded check of an aerodrome the group which limits it, if one does.
func markLimitedChecks(findings []Finding, wctx *aerodromeWeatherContext) {
	for i := range findings {
		f := &findings[i]
		if f.Kind != KindCheck || f.CheckCode == nil || f.Rating == nil ||
			*f.Rating != RatingUnknown && deref(f.SubType) != SubTypeIncomplete {
			continue
		}
		switch wctx.gapCapReason(*f.CheckCode) {
		case capReasonHazard:
			f.limitedBy = limitUnratedGroup
		case capReasonUnknownGroup, capReasonUnreadable:
			f.limitedBy = limitUnreadableGroup
		default:
			if slices.ContainsFunc(restsOn(wctx, f.InputIDs), func(input SnapshotInput) bool {
				return hasUnreadableElement(input, *f.CheckCode)
			}) {
				f.limitedBy = limitUnreadableGroup
			}
		}
	}
}

// hasUnreadableElement reports whether the report of an input gives the value of a check with slashes.
func hasUnreadableElement(input SnapshotInput, check string) bool {
	var elements []weather.Elements
	if input.Source == sourceMetar {
		m, err := weather.ParseMetar(*input.Payload, input.FetchedAt)
		if err != nil {
			return false
		}
		elements = append(elements, m.Elements)
		for _, trend := range m.Trends {
			elements = append(elements, trend.Elements)
		}
	} else {
		t, err := weather.ParseTaf(*input.Payload, input.FetchedAt)
		if err != nil {
			return false
		}
		for _, g := range t.Groups {
			elements = append(elements, g.Elements)
		}
	}
	return slices.ContainsFunc(elements, func(e weather.Elements) bool {
		switch check {
		case rules.CheckCeiling:
			return e.CeilingUnknown
		case rules.CheckVisibility:
			return e.VisibilityUnknown
		case rules.CheckThunderstorm, rules.CheckFreezingPrecip:
			return e.WeatherUnknown
		case rules.CheckSurfaceWind, rules.CheckCrosswind, rules.CheckTailwind, rules.CheckGustSpread:
			return !isReadable(weather.Elements{Wind: e.Wind})
		default:
			return false
		}
	})
}

// limitedParts counts in the summary the checks which a group limits.
func limitedParts(limited map[string]int) []string {
	var parts []string
	for _, cause := range []string{limitUnreadableGroup, limitUnratedGroup} {
		n := limited[cause]
		if n == 0 {
			continue
		}
		noun := "checks"
		if n == 1 {
			noun = "check"
		}
		parts = append(parts, fmt.Sprintf("%d %s limited by %s", n, noun, cause))
	}
	return parts
}
