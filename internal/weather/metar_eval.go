package weather

import "time"

type trendTimeState struct {
	fmTime *time.Time
	tlTime *time.Time
	atTime *time.Time
}

// ResolveMetarTrendWindow resolves METAR trend time qualifiers (FMhhmm, TLhhmm, AThhmm)
// against obsUTC over the standard 2-hour ICAO Annex 3 trend validity [obsUTC, obsUTC+2h].
// Midnight rollovers are resolved deterministically relative to obsUTC with no wall-clock calls.
// When qualifiers are invalid, contradictory, inverted, or outside [obsUTC, obsUTC+2h], valid is false
// and the conservative full 2-hour interval [obsUTC, obsUTC+2h] is returned so hazards are never dropped.
// obsUTC: Observation timestamp in UTC.
// timeTokens: Parsed FM, TL, or AT trend time qualifiers.
func ResolveMetarTrendWindow(obsUTC time.Time, timeTokens []string) (time.Time, time.Time, bool, bool) {
	obs := obsUTC.UTC()
	trendEnd := obs.Add(metarTrendValidityH * time.Hour)
	if len(timeTokens) == 0 {
		return obs, trendEnd, false, true
	}

	var state trendTimeState
	for _, tok := range timeTokens {
		if !applyTrendTimeQualifier(obs, trendEnd, tok, &state) {
			return obs, trendEnd, false, false
		}
	}

	if state.atTime != nil {
		// ICAO Annex 3 AT indicates change at the given time persisting through the 2h trend window.
		return *state.atTime, trendEnd, false, true
	}

	start := obs
	end := trendEnd
	hasTL := false
	if state.fmTime != nil {
		start = *state.fmTime
	}
	if state.tlTime != nil {
		end = *state.tlTime
		hasTL = true
	}
	if end.Before(start) {
		return obs, trendEnd, false, false
	}
	return start, end, hasTL, true
}

// EvaluateMetarWithTrendsAt evaluates a parsed METAR and its TEMPO/BECMG trends over [WindowStartUTC, WindowEndUTC]
// and [CoreStartUTC, CoreEndUTC]. A trend may worsen the base observation or add hazards, but NEVER improves base.
// in: The METAR report, evaluation window bounds, elevation parameters, and explicit thresholds.
func EvaluateMetarWithTrendsAt(in MetarEvalInput) (MetarEvalResult, error) {
	if err := validateTafThresholds(in.Thresholds); err != nil {
		return MetarEvalResult{}, err
	}
	if in.Metar == nil || in.Metar.IsNil || in.Metar.IsCanceled {
		return MetarEvalResult{}, ErrNilOrCanceledMetar
	}

	th := in.Thresholds
	tafIn := TafEvalInput{
		StationElevFt: in.StationElevFt,
		FieldElevFt:   in.FieldElevFt,
		IsOwnStation:  in.IsOwnStation,
		Thresholds:    th,
	}

	var res MetarEvalResult
	if !in.TrendsAfterWindow {
		res = rateObservation(in.Metar, tafIn, th)
	}

	obs := in.Metar.IssuedAtUTC.UTC()
	trendEnd := obs.Add(metarTrendValidityH * time.Hour)
	coreStart, coreEnd := normalizeCoreWindow(in.WindowStartUTC, in.WindowEndUTC, in.CoreStartUTC, in.CoreEndUTC)

	for _, trend := range in.Metar.Trends {
		if trend.Kind != GroupKindTEMPO && trend.Kind != GroupKindBECMG {
			continue
		}
		tStart, tEnd, hasTL := resolvedTrendBounds(obs, trend)
		if in.TrendsAfterWindow && trend.Kind == GroupKindBECMG {
			// the new values hold from the start of the change on, so that no transition is left to downgrade
			tEnd, hasTL = trendEnd, false
		}
		evaluateMetarTrendInto(&res, trend, tStart, tEnd, trendEnd, hasTL, in.WindowStartUTC, in.WindowEndUTC,
			coreStart, coreEnd, tafIn, th)
	}

	return res, nil
}

// rateObservation rates what the report observed, without its trends.
func rateObservation(m *Metar, tafIn TafEvalInput, th TafThresholds) MetarEvalResult {
	res := MetarEvalResult{
		Ceiling:        rateCeiling(m.Elements, tafIn, th, ReportKindMetar, true),
		Visibility:     rateVisibility(m.Elements, th, ReportKindMetar, true),
		Thunderstorm:   rateThunderstorm(m.Elements, ReportKindMetar),
		FreezingPrecip: rateFreezingPrecip(m.Elements, ReportKindMetar),
	}
	if m.hasRecentWeather(isThunderstorm) {
		res.Thunderstorm = mergeCheck(res.Thunderstorm, recentWeatherRating())
	}
	if m.hasRecentWeather(isFreezingPrecip) {
		res.FreezingPrecip = mergeCheck(res.FreezingPrecip, recentWeatherRating())
	}
	return res
}

// recentWeatherRating rates a thunderstorm or freezing precipitation which has ended since the last report.
func recentWeatherRating() CheckRating {
	return CheckRating{
		Rating: RatingAmber, Basis: BasisPersonal, Callout: CalloutRecentWeather, SourceGroup: ReportKindMetar,
	}
}

// OverlappingMetarTrendWinds returns every individual wind reading from TEMPO and BECMG trends
// overlapping [windowStart, windowEnd], annotated with core/transition metadata for crosswind evaluation.
// m: Parsed METAR observation.
// windowStart: Inclusive evaluation window start in UTC.
// windowEnd: Exclusive evaluation window end in UTC.
// coreStart: Inclusive core evaluation window start in UTC.
// coreEnd: Exclusive core evaluation window end in UTC.
func OverlappingMetarTrendWinds(
	m *Metar,
	windowStart time.Time,
	windowEnd time.Time,
	coreStart time.Time,
	coreEnd time.Time,
) []MetarTrendWind {
	if m == nil || m.IsNil || m.IsCanceled {
		return nil
	}
	obs := m.IssuedAtUTC.UTC()
	trendEnd := obs.Add(metarTrendValidityH * time.Hour)
	cStart, cEnd := normalizeCoreWindow(windowStart, windowEnd, coreStart, coreEnd)

	var out []MetarTrendWind
	for _, trend := range m.Trends {
		isChange := trend.Kind == GroupKindTEMPO || trend.Kind == GroupKindBECMG
		if !isChange || !trend.HasWind || trend.Elements.Wind == nil {
			continue
		}
		tStart, tEnd, hasTL := resolvedTrendBounds(obs, trend)
		overlapsWin, inCore, inTransition := classifyTrendOverlap(
			trend.Kind, tStart, tEnd, trendEnd, hasTL, windowStart, windowEnd, cStart, cEnd,
		)
		if !overlapsWin {
			continue
		}
		out = append(out, MetarTrendWind{
			TrendKind:    trend.Kind,
			InCore:       inCore,
			InTransition: inTransition,
			Wind:         *cloneWind(trend.Elements.Wind),
		})
	}
	return out
}

func applyTrendTimeQualifier(obs, trendEnd time.Time, tok string, st *trendTimeState) bool {
	prefix, hour, minute, ok := parseTrendTimeToken(tok)
	if !ok {
		return false
	}
	resolved, inRange := resolveTrendClockTime(obs, trendEnd, hour, minute)
	if !inRange {
		return false
	}
	t := resolved
	switch prefix {
	case GroupKindFM:
		if st.fmTime != nil || st.atTime != nil {
			return false
		}
		st.fmTime = &t
	case trendPrefixTL:
		if st.tlTime != nil || st.atTime != nil {
			return false
		}
		st.tlTime = &t
	case trendPrefixAT:
		if st.atTime != nil || st.fmTime != nil || st.tlTime != nil {
			return false
		}
		st.atTime = &t
	default:
		return false
	}
	return true
}

func resolveTrendClockTime(obs, trendEnd time.Time, hour, minute int) (time.Time, bool) {
	addDay := 0
	normHour := hour
	if normHour == maxHour {
		normHour = 0
		addDay = 1
	}

	baseDay := time.Date(obs.Year(), obs.Month(), obs.Day(), normHour, minute, 0, 0, time.UTC).AddDate(0, 0, addDay)
	for _, dayOffset := range []int{0, 1} {
		cand := baseDay.AddDate(0, 0, dayOffset)
		if !cand.Before(obs) && !cand.After(trendEnd) {
			return cand, true
		}
	}
	return time.Time{}, false
}

func resolvedTrendBounds(obs time.Time, trend MetarTrend) (time.Time, time.Time, bool) {
	if !trend.ValidFromUTC.IsZero() && !trend.ValidToUTC.IsZero() {
		return trend.ValidFromUTC.UTC(), trend.ValidToUTC.UTC(), trend.HasExplicitTL
	}
	start, end, hasTL, _ := ResolveMetarTrendWindow(obs, trend.TimeTokens)
	return start, end, hasTL
}

func normalizeCoreWindow(winStart, winEnd, coreStart, coreEnd time.Time) (time.Time, time.Time) {
	if coreStart.IsZero() && coreEnd.IsZero() {
		return winStart.UTC(), winEnd.UTC()
	}
	return coreStart.UTC(), coreEnd.UTC()
}

func trendIntervalOverlaps(tStart, tEnd, wStart, wEnd time.Time) bool {
	if tStart.Equal(tEnd) {
		return !tStart.Before(wStart) && !tStart.After(wEnd)
	}
	return IntervalsOverlap(tStart, tEnd, wStart, wEnd)
}

func classifyTrendOverlap(
	kind string,
	tStart, tEnd, trendEnd time.Time,
	hasTL bool,
	winStart, winEnd, coreStart, coreEnd time.Time,
) (bool, bool, bool) {
	if kind == GroupKindBECMG && hasTL && tEnd.Before(trendEnd) {
		settledOverlapsWin := trendIntervalOverlaps(tEnd, trendEnd, winStart, winEnd)
		settledOverlapsCore := trendIntervalOverlaps(tEnd, trendEnd, coreStart, coreEnd)
		transOverlapsWin := trendIntervalOverlaps(tStart, tEnd, winStart, winEnd)
		if !settledOverlapsWin && !transOverlapsWin {
			return false, false, false
		}
		if settledOverlapsWin || settledOverlapsCore {
			return true, true, false
		}
		return true, false, true
	}

	if !trendIntervalOverlaps(tStart, tEnd, winStart, winEnd) {
		return false, false, false
	}
	if kind == GroupKindBECMG {
		return true, true, false
	}
	return true, trendIntervalOverlaps(tStart, tEnd, coreStart, coreEnd), false
}

func evaluateMetarTrendInto(
	res *MetarEvalResult,
	trend MetarTrend,
	tStart, tEnd, trendEnd time.Time,
	hasTL bool,
	winStart, winEnd, coreStart, coreEnd time.Time,
	tafIn TafEvalInput,
	th TafThresholds,
) {
	overlapsWin, inCore, inTransition := classifyTrendOverlap(
		trend.Kind, tStart, tEnd, trendEnd, hasTL, winStart.UTC(), winEnd.UTC(), coreStart, coreEnd,
	)
	if !overlapsWin {
		return
	}

	res.OverlappingTrends = append(res.OverlappingTrends, trend)
	if trend.HasWind && trend.Elements.Wind != nil {
		res.TrendWinds = append(res.TrendWinds, MetarTrendWind{
			TrendKind:    trend.Kind,
			InCore:       inCore,
			InTransition: inTransition,
			Wind:         *cloneWind(trend.Elements.Wind),
		})
	}

	applyMetarTrendChecks(res, trend, inCore, inTransition, tafIn, th)
}

func applyMetarTrendChecks(
	res *MetarEvalResult,
	trend MetarTrend,
	inCore bool,
	inTransition bool,
	tafIn TafEvalInput,
	th TafThresholds,
) {
	source := trend.Kind
	if inTransition {
		source = GroupKindBECMGTransition
	}

	if trend.HasClouds {
		c := applyMetarTrendModifier(
			rateCeiling(trend.Elements, tafIn, th, source, false), trend.Kind, inCore, inTransition,
		)
		res.Ceiling = mergeCheck(res.Ceiling, c)
		ts := applyMetarTrendModifier(
			rateThunderstorm(trend.Elements, source), trend.Kind, inCore, inTransition,
		)
		res.Thunderstorm = mergeCheck(res.Thunderstorm, ts)
	}
	if el, ok := changedVisibility(trend.Elements, trend.HasVisibility); ok {
		v := applyMetarTrendModifier(
			rateVisibility(el, th, source, false), trend.Kind, inCore, inTransition,
		)
		res.Visibility = mergeCheck(res.Visibility, v)
	}
	if trend.HasWeather {
		ts := applyMetarTrendModifier(
			rateThunderstorm(trend.Elements, source), trend.Kind, inCore, inTransition,
		)
		res.Thunderstorm = mergeCheck(res.Thunderstorm, ts)
		fz := applyMetarTrendModifier(
			rateFreezingPrecip(trend.Elements, source), trend.Kind, inCore, inTransition,
		)
		res.FreezingPrecip = mergeCheck(res.FreezingPrecip, fz)
	}
}

func applyMetarTrendModifier(c CheckRating, kind string, inCore, inTransition bool) CheckRating {
	if inTransition {
		if c.Rating == RatingRed || c.Rating == RatingAmber {
			c.Rating = RatingAmber
			c.Basis = BasisPersonal
			c.Callout = calloutBecmgTransition
		}
		return c
	}
	if kind == GroupKindTEMPO && !inCore && c.Rating == RatingRed {
		c.Rating = RatingAmber
		c.Basis = BasisPersonal
		c.Callout = calloutTempoOutsideCore
	}
	return c
}
