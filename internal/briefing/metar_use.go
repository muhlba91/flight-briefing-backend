package briefing

import (
	"fmt"
	"slices"
	"strings"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// metarUsage is what the METAR of a station may do. A higher value allows less.
type metarUsage int

const (
	// metarRates lets the METAR rate a check like any report.
	metarRates metarUsage = iota
	// metarWorsens lets the METAR make a check worse, never green.
	metarWorsens
	// metarWorsensHazards is metarWorsens without what the METAR cannot tell, as that makes no check worse.
	metarWorsensHazards
	// metarNote leaves the METAR out of the rating.
	metarNote
)

// admits reports whether a rating of the METAR takes part in a check.
func (u metarUsage) admits(rating string, subType *string, sensorMissing bool) bool {
	switch u {
	case metarRates:
		return true
	case metarWorsens:
		return isEscalatingWeatherRating(rating)
	case metarWorsensHazards:
		return isEscalatingWeatherRating(rating) && (!sensorMissing || !isIncomplete(rating, deref(subType)))
	case metarNote:
	}
	return false
}

func isIncomplete(rating, subType string) bool {
	return rating == RatingPurple && subType != SubTypeJudgement
}

// isTafStation reports whether the station is pinned for its TAF only. The station of the aerodrome is its local
// one whatever its pin says.
func isTafStation(st weather.SelectedStation) bool {
	return st.PinRole == pinRoleTaf && st.Category != weather.StationCategoryOwn
}

// isLocal reports whether the station reports for the aerodrome: its own or a reference station, not one which is
// pinned for its TAF.
func isLocal(st weather.SelectedStation) bool {
	return isOwnOrRefCategory(st.Category) && !isTafStation(st)
}

// stationMetarUse says what the METAR of a station may do at the most, before any check is looked at.
func stationMetarUse(role string, st weather.SelectedStation, mode metarEvalMode) metarUsage {
	departing := role == RoleQuickCheck || role == RoleDeparture
	switch {
	case mode == metarModeContextOnly:
		return metarNote
	// destination and alternate leave out only the automatically chosen distant stations
	case !departing && st.Category == weather.StationCategoryDistantProxy:
		return metarNote
	case mode == metarModeEscalation:
		return metarWorsens
	default:
		return metarRates
	}
}

// metarUse is the one place which decides what a METAR may do for a check.
func metarUse(wctx *aerodromeWeatherContext, pm preparedMetar, check string) metarUsage {
	use := pm.use
	if use == metarNote {
		return use
	}
	if pm.mode == metarModeEscalation {
		use = escalationUse(wctx, pm, check)
	} else if isThunderstormOrFreezing(check) && pm.metar.Elements.WeatherUnknown && anotherReportsWeather(wctx, pm) {
		use = metarWorsensHazards
	}
	if !isTafStation(pm.selected) {
		if isDistantPin(pm.selected) {
			return max(use, metarWorsens)
		}
		if isReferenceGap(wctx, pm, check) {
			return max(use, metarWorsensHazards)
		}
		return use
	}
	if !ownMetarComplete(wctx, check) {
		return max(use, metarWorsens)
	}
	if isThunderstormOrFreezing(check) {
		return metarWorsensHazards
	}
	return metarNote
}

func isThunderstormOrFreezing(check string) bool {
	return check == rules.CheckThunderstorm || check == rules.CheckFreezingPrecip
}

// escalationUse decides for a METAR 2 to 3 h ahead. A TAF which rates the check leaves it only what is worse, without
// what it cannot tell. Else the METAR of a local station rates like any report.
func escalationUse(wctx *aerodromeWeatherContext, pm preparedMetar, check string) metarUsage {
	switch {
	case tafRates(wctx, check):
		return metarWorsensHazards
	case isLocal(pm.selected):
		return metarRates
	default:
		return metarWorsens
	}
}

// tafRates reports whether a TAF gives a rating for the check. No TAF has a temperature or a dewpoint.
func tafRates(wctx *aerodromeWeatherContext, check string) bool {
	switch check {
	case rules.CheckDewpointSpread:
		return false
	case rules.CheckSurfaceWind:
		return slices.ContainsFunc(wctx.overlappingTafs, func(pt preparedTaf) bool {
			return slices.ContainsFunc(extractTafWindInputs(pt, wctx.aerodrome), func(wc crosswind.WindInput) bool {
				return hasReadingSpeed(wc) || hasReadingGust(wc)
			})
		})
	default:
		return len(wctx.overlappingTafs) > 0
	}
}

// anotherReportsWeather reports whether a local METAR of another station gives its present weather, also that there
// is none.
func anotherReportsWeather(wctx *aerodromeWeatherContext, pm preparedMetar) bool {
	return slices.ContainsFunc(wctx.ratedMetars, func(other preparedMetar) bool {
		return other.selected.Station.ICAO != pm.selected.Station.ICAO && isLocal(other.selected) &&
			!metarHasWeatherUnknown(other.metar, other.eval.OverlappingTrends)
	})
}

// sensorMissing reports whether a METAR rates the check incomplete only because it lacks the value. An unreadable
// cloud base and fog without a visibility are no missing sensor.
func sensorMissing(pm preparedMetar, check string) bool {
	el := pm.metar.Elements
	switch check {
	case rules.CheckVisibility:
		fog := len(el.FogGroups()) > 0 ||
			slices.ContainsFunc(pm.eval.OverlappingTrends, func(t weather.MetarTrend) bool {
				return weather.FogWithoutVisibility(t.Elements, t.HasVisibility) || t.Elements.VisibilityUnknown
			})
		return el.VisibilityM == nil && !el.CAVOK && !fog
	case rules.CheckThunderstorm, rules.CheckFreezingPrecip:
		return metarHasWeatherUnknown(pm.metar, pm.eval.OverlappingTrends)
	case rules.CheckSurfaceWind:
		return !isFullWind(el.Wind)
	default:
		return false
	}
}

// listMissingSensors lists the values which a METAR lacks and which make no check worse for that reason.
func listMissingSensors(wctx *aerodromeWeatherContext, minSpread float64) []NotCheckedItem {
	var items []NotCheckedItem
	// without a spread which rates it the dewpoint check says so itself
	hasSpread := slices.ContainsFunc(wctx.ratedMetars, func(pm preparedMetar) bool {
		if pm.metar.SpreadC == nil {
			return false
		}
		cand := rateMetarDewpoint(pm, minSpread)
		return metarUse(wctx, pm, rules.CheckDewpointSpread).admits(cand.rating, nil, false)
	})
	list := func(item string) {
		items = append(items, NotCheckedItem{ID: mustUUIDv7(), Item: item, Reason: ReasonMissing})
	}
	for _, pm := range wctx.ratedMetars {
		// for a station pinned for its TAF its note says it
		if isTafStation(pm.selected) {
			continue
		}
		if hasSpread && pm.metar.SpreadC == nil && metarUse(wctx, pm, rules.CheckDewpointSpread) != metarNote {
			list(pm.selected.Station.ICAO + " METAR without dewpoint")
		}
		for _, value := range []struct{ check, name string }{
			{rules.CheckVisibility, "visibility"},
			{rules.CheckSurfaceWind, "wind"},
		} {
			use := metarUse(wctx, pm, value.check)
			counts := use != metarNote && (pm.mode == metarModeEscalation || use == metarWorsensHazards)
			if !counts || !sensorMissing(pm, value.check) {
				continue
			}
			item := fmt.Sprintf("%s METAR without %s", pm.selected.Station.ICAO, value.name)
			// no check rates this weather by itself, so it is named with the gap
			if value.check == rules.CheckVisibility && len(pm.metar.Elements.Weather) > 0 {
				item += " (reports " + rawWeather(pm.metar.Elements) + ")"
			}
			list(item)
		}
	}
	return items
}

func rawWeather(el weather.Elements) string {
	groups := make([]string, 0, len(el.Weather))
	for _, w := range el.Weather {
		groups = append(groups, w.Raw)
	}
	return strings.Join(groups, " ")
}

// isReferenceGap reports whether the METAR of a reference station has nothing to add to a complete own one unless it
// is worse: it is older, or lacks the wind for a wind check.
func isReferenceGap(wctx *aerodromeWeatherContext, pm preparedMetar, check string) bool {
	if pm.selected.Category != weather.StationCategoryReference || !ownMetarComplete(wctx, check) {
		return false
	}
	if check == rules.CheckSurfaceWind && !isFullWind(pm.metar.Elements.Wind) {
		return true
	}
	return slices.ContainsFunc(wctx.ratedMetars, func(own preparedMetar) bool {
		return own.selected.Category == weather.StationCategoryOwn &&
			pm.metar.IssuedAtUTC.Before(own.metar.IssuedAtUTC)
	})
}

// ownMetarComplete reports whether the METAR of the aerodrome itself is current, read in full and gives the value
// which the check needs. The four wind checks need the same one.
func ownMetarComplete(wctx *aerodromeWeatherContext, check string) bool {
	if wctx.ownMetarDoubtful {
		return false
	}
	found := false
	for _, pm := range wctx.ratedMetars {
		if pm.selected.Category != weather.StationCategoryOwn {
			continue
		}
		if pm.hasUnknownToks || !givesValue(pm, check) {
			return false
		}
		found = true
	}
	return found
}

// givesValue reports whether a METAR and its trends over the window give what the check rates.
func givesValue(pm preparedMetar, check string) bool {
	el := pm.metar.Elements
	switch check {
	case rules.CheckCeiling:
		sky := el.CAVOK || el.ClearClouds || len(el.Clouds) > 0 || el.VerticalVisibilityFt != nil
		return sky && !el.CeilingUnknown && !isIncomplete(pm.eval.Ceiling.Rating, pm.eval.Ceiling.SubType)
	case rules.CheckVisibility:
		value := el.CAVOK || el.VisibilityM != nil
		return value && !el.VisibilityUnknown &&
			!isIncomplete(pm.eval.Visibility.Rating, pm.eval.Visibility.SubType)
	case rules.CheckThunderstorm, rules.CheckFreezingPrecip:
		return !metarHasWeatherUnknown(pm.metar, pm.eval.OverlappingTrends)
	case rules.CheckDewpointSpread:
		return pm.metar.SpreadC != nil
	default:
		return isFullWind(el.Wind) &&
			!slices.ContainsFunc(pm.eval.TrendWinds, func(t weather.MetarTrendWind) bool {
				return !isFullWind(&t.Wind)
			})
	}
}

// isFullWind reports whether a wind has a direction or is variable, and has a speed.
func isFullWind(w *weather.Wind) bool {
	if w == nil || w.DirectionUnknown {
		return false
	}
	return w.IsCalm || w.SpeedKt != nil && (w.DirectionDeg != nil || w.IsVariable)
}
