package briefing

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// rememberAfterMetar keeps the trends of a rated METAR which reach the time shortly after the window.
func rememberAfterMetar(
	wctx *aerodromeWeatherContext,
	inputID uuid.UUID,
	st weather.SelectedStation,
	metar *weather.Metar,
	ad AerodromeEvalInput,
	staleAt time.Time,
	use metarUsage,
	mode metarEvalMode,
	thresholds weather.TafThresholds,
) {
	if wctx.afterStart.IsZero() {
		return
	}
	eval, err := weather.EvaluateMetarWithTrendsAt(weather.MetarEvalInput{
		Metar:             metar,
		WindowStartUTC:    wctx.afterStart,
		WindowEndUTC:      wctx.afterEnd,
		CoreStartUTC:      wctx.afterStart,
		CoreEndUTC:        wctx.afterEnd,
		StationElevFt:     st.Station.ElevationFt,
		FieldElevFt:       ad.Aerodrome.ElevationFt,
		IsOwnStation:      st.Category == weather.StationCategoryOwn,
		Thresholds:        thresholds,
		TrendsAfterWindow: true,
	})
	if err != nil || len(eval.OverlappingTrends) == 0 {
		return
	}
	wctx.afterMetars = append(wctx.afterMetars, preparedMetar{
		inputID: inputID, selected: st, metar: metar, eval: eval, staleAt: staleAt, use: use, mode: mode,
	})
}

// rememberAfterTaf keeps a TAF with conditions shortly after the window.
func rememberAfterTaf(
	wctx *aerodromeWeatherContext,
	inputID uuid.UUID,
	st weather.SelectedStation,
	taf *weather.Taf,
	staleAt time.Time,
	ad AerodromeEvalInput,
	thresholds weather.TafThresholds,
) {
	if wctx.afterStart.IsZero() {
		return
	}
	eval, err := weather.EvaluateTafAt(weather.TafEvalInput{
		Taf:            taf,
		TargetTimeUTC:  ad.TargetTime.UTC(),
		WindowStartUTC: wctx.afterStart,
		WindowEndUTC:   wctx.afterEnd,
		CoreStartUTC:   wctx.afterStart,
		CoreEndUTC:     wctx.afterEnd,
		StationElevFt:  st.Station.ElevationFt,
		FieldElevFt:    ad.Aerodrome.ElevationFt,
		IsOwnStation:   st.Category == weather.StationCategoryOwn,
		Thresholds:     thresholds,
		FullBecmg:      true,
	})
	if err != nil {
		return
	}
	wctx.afterTafs = append(wctx.afterTafs, preparedTaf{
		inputID: inputID, selected: st, taf: taf, eval: eval, staleAt: staleAt,
	})
}

// mergeAfterWindow adds the red conditions shortly after the window to a check, as amber. A check without any
// rating stays unknown, which is worse. Only a report which makes the check worse counts as its input.
func mergeAfterWindow(
	merged *mergedWeatherCheck,
	wctx *aerodromeWeatherContext,
	check string,
	rateMetar func(preparedMetar) mergedWeatherCheck,
	rateTaf func(preparedTaf) mergedWeatherCheck,
) *mergedWeatherCheck {
	if merged == nil || merged.rating == RatingUnknown {
		return merged
	}
	cands := make([]mergedWeatherCheck, 0, len(wctx.afterMetars)+len(wctx.afterTafs))
	for _, pm := range wctx.afterMetars {
		if metarUse(wctx, pm, check) != metarNote {
			cands = append(cands, rateMetar(pm))
		}
	}
	for _, pt := range wctx.afterTafs {
		if cand := rateTaf(pt); tafCountsAfter(wctx, pt, check, cand.rating) {
			cands = append(cands, cand)
		}
	}
	for _, cand := range cands {
		if cand.rating != RatingRed {
			continue
		}
		basis := BasisPersonal
		cand.rating, cand.subType, cand.basis, cand.callout = RatingAmber, nil, &basis, calloutAfterWindow
		rank, mergedRank := weather.RatingRank(cand.rating), weather.RatingRank(merged.rating)
		if rank > mergedRank || rank == mergedRank && isWeatherNumericallyWorse(cand, *merged) {
			merged = mergeWeatherCandidate(merged, cand)
		}
	}
	return merged
}

// ratesHazardAfter reports whether the report of the input makes thunderstorm or freezing precipitation amber shortly
// after the window, by the same rule as mergeAfterWindow.
func ratesHazardAfter(wctx *aerodromeWeatherContext, inputID uuid.UUID) bool {
	metar := slices.ContainsFunc(wctx.afterMetars, func(pm preparedMetar) bool {
		return pm.inputID == inputID &&
			(metarUse(wctx, pm, rules.CheckThunderstorm) != metarNote && pm.eval.Thunderstorm.Rating == RatingRed ||
				metarUse(wctx, pm, rules.CheckFreezingPrecip) != metarNote && pm.eval.FreezingPrecip.Rating == RatingRed)
	})
	return metar || slices.ContainsFunc(wctx.afterTafs, func(pt preparedTaf) bool {
		ts, fz := pt.eval.Thunderstorm.Rating, pt.eval.FreezingPrecip.Rating
		return pt.inputID == inputID &&
			(ts == RatingRed && tafCountsAfter(wctx, pt, rules.CheckThunderstorm, ts) ||
				fz == RatingRed && tafCountsAfter(wctx, pt, rules.CheckFreezingPrecip, fz))
	})
}

// windSource is the report which made a wind check worse.
type windSource struct {
	inputID uuid.UUID
	staleAt time.Time
}

// afterWindowWinds says which wind checks the time after the window decides.
type afterWindowWinds struct {
	// sources holds the report of each such check by its check code
	sources map[string]windSource
	// ratings holds what decides a check with a runway, of which only the rating and reason count
	ratings map[string]crosswind.CheckResult
	// deciding holds the station of each such check, which can differ from the one its values name
	deciding map[string]string
}

// addSources gives each such finding the input and the end of its report. A finding with a runway also takes its
// rating and reason here: its values stay those of the window, so that no runway end which is red there looks better.
func (a afterWindowWinds) addSources(findings []Finding, wctx *aerodromeWeatherContext) {
	for i := range findings {
		source, ok := a.sources[*findings[i].CheckCode]
		if !ok {
			continue
		}
		findings[i].InputIDs = dedupUUIDs(append(slices.Clone(findings[i].InputIDs), source.inputID))
		findings[i].StaleAt = minTimePtr(findings[i].StaleAt, &source.staleAt)

		if station, after := a.deciding[*findings[i].CheckCode]; after {
			setViaStation(&findings[i], wctx, station)
		}

		check, decided := a.ratings[*findings[i].CheckCode]
		if !decided {
			continue
		}
		// the caps of a green check do not concern an amber one
		rating, subType, reason := finalizeWindCheck(
			check, wctx, "", false, "", true, wctx.aerodrome.Aerodrome.ICAO,
		)
		findings[i].Rating, findings[i].SubType, findings[i].Reason = &rating, subType, reason
		findings[i].Basis, findings[i].ExceedsRed = &check.Basis, check.ExceedsRed
	}
}

// addAfterWindowWind replaces the wind checks in res which a wind over a red limit shortly after the window makes
// worse, also a gust left to judgment. Each report is evaluated on its own, so that nothing else of it counts.
func addAfterWindowWind(
	res *crosswind.EvalResult,
	wctx *aerodromeWeatherContext,
	aircraft *crosswind.AircraftLimits,
	fixed crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) (afterWindowWinds, error) {
	winds := afterWindowWinds{
		sources: map[string]windSource{}, ratings: map[string]crosswind.CheckResult{}, deciding: map[string]string{},
	}
	xw, tw := res.Crosswind, res.Tailwind
	evaluate := func(cases []crosswind.WindInput, source windSource) error {
		if len(cases) == 0 {
			return nil
		}
		after, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: wctx.aerodrome.Aerodrome.ICAO,
			Runways:       wctx.aerodrome.Runways,
			WindCases:     cases,
			Aircraft:      aircraft,
			Fixed:         fixed,
			Personal:      personal,
		})
		if err != nil {
			return fmt.Errorf("failed to evaluate the wind after the window: %w", err)
		}
		// the runway of the window, its components and the runway ends stay in res
		if keepAfterWindow(&xw, after.Crosswind, aircraft != nil && aircraft.Unverified) {
			winds.sources[rules.CheckCrosswind], winds.ratings[rules.CheckCrosswind] = source, xw
			winds.deciding[rules.CheckCrosswind] = xw.StationICAO
		}
		if keepAfterWindow(&tw, after.Tailwind, false) {
			winds.sources[rules.CheckTailwind], winds.ratings[rules.CheckTailwind] = source, tw
			winds.deciding[rules.CheckTailwind] = tw.StationICAO
		}
		if keepAfterWindow(&res.SurfaceWind, after.SurfaceWind, false) {
			winds.sources[rules.CheckSurfaceWind] = source
			winds.deciding[rules.CheckSurfaceWind] = after.SurfaceWind.StationICAO
			res.GoverningSurfaceWindKt = after.GoverningSurfaceWindKt
		}
		if keepAfterWindow(&res.GustSpread, after.GustSpread, false) {
			winds.sources[rules.CheckGustSpread] = source
			winds.deciding[rules.CheckGustSpread] = after.GustSpread.StationICAO
			res.GoverningGustSpreadKt = after.GoverningGustSpreadKt
		}
		return nil
	}

	for _, pm := range wctx.afterMetars {
		if err := evaluate(afterMetarWinds(wctx, pm), windSource{pm.inputID, pm.staleAt}); err != nil {
			return winds, err
		}
	}
	for _, pt := range wctx.afterTafs {
		if err := evaluate(countingAfterTafWinds(pt, wctx), windSource{pt.inputID, pt.staleAt}); err != nil {
			return winds, err
		}
	}
	return winds, nil
}

// keepAfterWindow puts a red wind shortly after the window into cur, as amber, when that is worse. An unknown
// check stays unknown.
func keepAfterWindow(cur *crosswind.CheckResult, after crosswind.CheckResult, unverified bool) bool {
	if cur.Rating == RatingUnknown || (after.Rating != RatingRed && !after.ExceedsRed) {
		return false
	}
	incomplete := unverified || (cur.Rating == RatingAmber && cur.SubType == SubTypeIncomplete)
	after.Rating, after.ExceedsRed, after.SubType = RatingAmber, false, ""
	if incomplete {
		after.SubType = SubTypeIncomplete
	}
	after.Reason += " (" + calloutAfterWindow + ")"
	rank, curRank := windCheckSeverityRank(after), windCheckSeverityRank(*cur)
	if rank < curRank || (rank == curRank && after.ValueKt <= cur.ValueKt) {
		return false
	}
	*cur = after
	return true
}

func afterMetarWinds(wctx *aerodromeWeatherContext, pm preparedMetar) []crosswind.WindInput {
	if metarUse(wctx, pm, rules.CheckSurfaceWind) == metarNote {
		return nil
	}
	return afterMetarTrendWinds(pm)
}

func afterMetarTrendWinds(pm preparedMetar) []crosswind.WindInput {
	cases := make([]crosswind.WindInput, 0, len(pm.eval.TrendWinds))
	for _, tw := range pm.eval.TrendWinds {
		cases = append(cases, packGroupWindInput(
			&tw.Wind, pm.selected.Station.ICAO, pm.selected.Category, mapMetarTrendWindSourceKind(tw),
			pm.metar.IssuedAtUTC, &pm.staleAt,
		))
	}
	return cases
}

func countingAfterTafWinds(pt preparedTaf, wctx *aerodromeWeatherContext) []crosswind.WindInput {
	if !tafCountsAfter(wctx, pt, rules.CheckSurfaceWind, "") {
		return nil
	}
	return afterTafWinds(pt, wctx)
}

func afterTafWinds(pt preparedTaf, wctx *aerodromeWeatherContext) []crosswind.WindInput {
	var cases []crosswind.WindInput
	add := func(w *weather.Wind, sourceKind, period string) {
		if w != nil {
			cases = append(cases, packGroupWindInput(
				w, pt.selected.Station.ICAO, pt.selected.Category, sourceKind, pt.taf.IssuedAtUTC, &pt.staleAt,
			))
			setPeriod(cases[len(cases)-1:], period)
		}
	}
	for _, seg := range pt.eval.PrevailingSegments {
		if seg.Before != nil {
			add(seg.Before.Wind, crosswind.SourceTafPrevailing, seg.Period())
		}
		add(seg.Elements.Wind, crosswind.SourceTafPrevailing, seg.Period())
	}
	for _, g := range pt.eval.OverlappingChangeGroups {
		if g.HasWind {
			add(g.Elements.Wind, mapTafOverlaySourceKind(g, wctx.afterStart, wctx.afterEnd), g.Period())
		}
	}
	return cases
}
