package briefing

import (
	"slices"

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
func (u metarUsage) admits(rating string, subType *string) bool {
	switch u {
	case metarRates:
		return true
	case metarWorsens:
		return isEscalatingWeatherRating(rating)
	case metarWorsensHazards:
		return isEscalatingWeatherRating(rating) && !isIncomplete(rating, deref(subType))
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

// stationMetarUse says what the METAR of a station may do at the most, before any check is looked at.
func stationMetarUse(role string, st weather.SelectedStation, mode metarEvalMode) metarUsage {
	departing := role == RoleQuickCheck || role == RoleDeparture
	switch {
	case mode == metarModeContextOnly:
		return metarNote
	// destination and alternate use own and reference stations only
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
	if use == metarNote || !isTafStation(pm.selected) {
		return use
	}
	if !ownMetarComplete(wctx, check) {
		return max(use, metarWorsens)
	}
	if check == rules.CheckThunderstorm || check == rules.CheckFreezingPrecip {
		return metarWorsensHazards
	}
	return metarNote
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
