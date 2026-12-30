package briefing

import (
	"slices"
	"time"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// tafCounts is the one place which decides whether a rating of a TAF takes part in a check. While the own TAF is
// complete for it, another station's rates only its thunderstorm and freezing precipitation.
func tafCounts(wctx *aerodromeWeatherContext, pt preparedTaf, check, rating string) bool {
	if pt.selected.Category == weather.StationCategoryOwn || !ownTafComplete(wctx, check) {
		return true
	}
	return isThunderstormOrFreezing(check) && (rating == RatingRed || rating == RatingAmber)
}

// tafCountsAfter is tafCounts shortly after the window, for which the own TAF has to be complete there too.
func tafCountsAfter(wctx *aerodromeWeatherContext, pt preparedTaf, check, rating string) bool {
	return tafCounts(wctx, pt, check, rating) || !ownTafCompleteAfter(wctx, check)
}

// ownTafCompleteAfter reports whether the TAFs of the aerodrome itself are complete for the check over the window and
// shortly after it.
func ownTafCompleteAfter(wctx *aerodromeWeatherContext, check string) bool {
	if !ownTafComplete(wctx, check) {
		return false
	}
	var own []preparedTaf
	for _, pt := range wctx.afterTafs {
		if pt.selected.Category != weather.StationCategoryOwn {
			continue
		}
		if !tafGivesValue(pt.eval, check) {
			return false
		}
		own = append(own, pt)
	}
	// the end of the span is exclusive
	return coverTogether(own, wctx.afterStart, wctx.afterEnd.Add(-time.Nanosecond))
}

// ownTafComplete reports whether the TAFs of the aerodrome itself can be trusted in full, cover the window together
// and give what the check rates. No TAF has a temperature or a dewpoint.
func ownTafComplete(wctx *aerodromeWeatherContext, check string) bool {
	if wctx.ownTafDoubtful || check == rules.CheckDewpointSpread {
		return false
	}
	var own []preparedTaf
	for _, pt := range wctx.overlappingTafs {
		if pt.selected.Category != weather.StationCategoryOwn {
			continue
		}
		if pt.hasUnknownToks || !tafGivesValue(pt.eval, check) {
			return false
		}
		own = append(own, pt)
	}
	return coverTogether(own, wctx.aerodrome.WindowStart, wctx.aerodrome.WindowEnd)
}

// tafGivesValue reports whether every part of a TAF over the window which concerns the check gives what it rates.
func tafGivesValue(eval weather.TafEvalResult, check string) bool {
	for _, seg := range eval.PrevailingSegments {
		if seg.Before != nil && !prevailingGivesValue(*seg.Before, check) {
			return false
		}
		if !prevailingGivesValue(seg.Elements, check) {
			return false
		}
	}
	return !slices.ContainsFunc(eval.OverlappingChangeGroups, func(g weather.TafGroup) bool {
		return !changeGivesValue(g, check)
	})
}

// prevailingGivesValue is tafGivesValue for conditions which hold by themselves, so that nothing may be left out.
func prevailingGivesValue(el weather.Elements, check string) bool {
	switch check {
	case rules.CheckCeiling:
		sky := el.CAVOK || el.ClearClouds || len(el.Clouds) > 0 || el.VerticalVisibilityFt != nil
		return sky && !el.CeilingUnknown
	case rules.CheckVisibility:
		return (el.CAVOK || el.VisibilityM != nil) && !el.VisibilityUnknown
	case rules.CheckThunderstorm, rules.CheckFreezingPrecip:
		return !el.WeatherUnknown
	default:
		return isFullWind(el.Wind)
	}
}

// changeGivesValue is tafGivesValue for a TEMPO or PROB group, which leaves out what it does not change.
func changeGivesValue(g weather.TafGroup, check string) bool {
	el := g.Elements
	switch check {
	case rules.CheckCeiling:
		return !el.CeilingUnknown
	case rules.CheckVisibility:
		return !el.VisibilityUnknown && !weather.FogWithoutVisibility(el, g.HasVisibility)
	case rules.CheckThunderstorm, rules.CheckFreezingPrecip:
		return !el.WeatherUnknown
	default:
		return !g.HasWind || isFullWind(el.Wind)
	}
}

// coverTogether reports whether the validities of the TAFs leave no gap from start to end.
func coverTogether(tafs []preparedTaf, start, end time.Time) bool {
	at := start
	for {
		i := slices.IndexFunc(tafs, func(pt preparedTaf) bool {
			return !pt.taf.ValidFromUTC.After(at) && pt.taf.ValidToUTC.After(at)
		})
		if i < 0 {
			return false
		}
		if at = tafs[i].taf.ValidToUTC; !at.Before(end) {
			return true
		}
	}
}
