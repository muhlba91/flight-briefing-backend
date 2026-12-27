package weather

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// AdjustCeilingForElevation conservatively adjusts a non-own station cloud base or vertical visibility
// to the target aerodrome elevation: baseFt + min(0, stationElevFt - fieldElevFt).
// baseFt: Cloud base or vertical visibility reported above the reporting station in feet.
// stationElevFt: Reporting station elevation in feet.
// fieldElevFt: Target aerodrome elevation in feet.
func AdjustCeilingForElevation(baseFt, stationElevFt, fieldElevFt int) int {
	diff := stationElevFt - fieldElevFt
	if diff < 0 {
		return baseFt + diff
	}
	return baseFt
}

// RatingRank returns a consistent severity rank for weather check ratings
// (unknown < green < purple < amber < red).
// rating: A weather rating constant.
func RatingRank(rating string) int {
	switch rating {
	case RatingRed:
		return rankRed
	case RatingAmber:
		return rankAmber
	case RatingPurple:
		return rankPurple
	case RatingGreen:
		return rankGreen
	default:
		return rankUnknown
	}
}

// RateCeilingFt evaluates an optional field-adjusted ceiling height in feet against personal and red limits.
// ceilingFt: Adjusted ceiling height in feet AAL, or nil when no ceiling layer is present.
// ceilingUnknown: True when cloud cover or height was partly unknown (for example BKN///, VV///, ///025).
// clearOrHasClouds: True when CAVOK, an explicit clear-sky token, or at least one cloud layer was reported.
// greenMinFt: Personal green ceiling threshold in feet AAL.
// redBelowFt: Fixed legal/safety red ceiling threshold in feet AAL.
func RateCeilingFt(ceilingFt *int, ceilingUnknown, clearOrHasClouds bool, greenMinFt, redBelowFt int) CheckRating {
	if ceilingFt == nil {
		if ceilingUnknown || !clearOrHasClouds {
			return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, CeilingUnknown: true}
		}
		return CheckRating{Rating: RatingGreen, Basis: BasisPersonal}
	}

	adjusted := *ceilingFt
	c := CheckRating{AdjustedCeilingFt: &adjusted, CeilingUnknown: ceilingUnknown}
	switch {
	case adjusted < redBelowFt:
		c.Rating = RatingRed
		c.Basis = BasisLegal
	case adjusted < greenMinFt:
		c.Rating = RatingAmber
		c.Basis = BasisPersonal
	default:
		c.Rating = RatingGreen
		c.Basis = BasisPersonal
	}
	if ceilingUnknown && c.Rating == RatingGreen {
		c.Rating = RatingPurple
		c.SubType = SubTypeIncomplete
		c.Basis = ""
	}
	return c
}

// BuildTafTimeline constructs the prevailing timeline (BASE, FM, BECMG_TRANSITION, settled BECMG)
// from a parsed TAF report.
// taf: The parsed TAF report; NIL or canceled TAFs return ErrNilOrCanceledTaf.
func BuildTafTimeline(taf *Taf) ([]TafSegment, error) {
	if taf == nil || taf.IsNil || taf.IsCanceled {
		return nil, ErrNilOrCanceledTaf
	}
	if len(taf.Groups) == 0 {
		return nil, ErrInvalidValidity
	}

	base := cloneElements(taf.Groups[0].Elements)
	segments := []TafSegment{
		{
			Kind:     GroupKindBase,
			StartUTC: taf.ValidFromUTC,
			EndUTC:   taf.ValidToUTC,
			Elements: base,
		},
	}
	var extraSegments []TafSegment
	currentState := cloneElements(base)

	for _, g := range taf.Groups[1:] {
		if isChangeGroupOutOfValidity(g, taf.ValidFromUTC, taf.ValidToUTC) {
			extraSegments = appendOutOfValiditySegment(extraSegments, currentState, g, taf.ValidToUTC)
			continue
		}
		switch g.Kind {
		case GroupKindFM:
			if len(segments) > 0 && g.ValidFromUTC.Before(segments[len(segments)-1].EndUTC) {
				segments[len(segments)-1].EndUTC = g.ValidFromUTC
			}
			currentState = cloneElements(g.Elements)
			segments = append(segments, TafSegment{
				Kind:     GroupKindFM,
				StartUTC: g.ValidFromUTC,
				EndUTC:   taf.ValidToUTC,
				Elements: cloneElements(currentState),
			})
		case GroupKindBECMG:
			before := cloneElements(currentState)
			after := mergeBecmgElements(before, g)
			if len(segments) > 0 && g.ValidFromUTC.Before(segments[len(segments)-1].EndUTC) {
				segments[len(segments)-1].EndUTC = g.ValidFromUTC
			}
			segments = append(segments,
				TafSegment{
					Kind:     GroupKindBECMGTransition,
					StartUTC: g.ValidFromUTC,
					EndUTC:   g.ValidToUTC,
					Before:   &before,
					Elements: cloneElements(after),
				},
				TafSegment{
					Kind:     GroupKindBECMG,
					StartUTC: g.ValidToUTC,
					EndUTC:   taf.ValidToUTC,
					Elements: cloneElements(after),
				},
			)
			currentState = after
		}
	}

	segments = append(segments, extraSegments...)
	return pruneEmptySegments(segments), nil
}

// appendOutOfValiditySegment records prevailing segments for FM or BECMG groups whose timestamps fall
// outside [ValidFromUTC, ValidToUTC]. Past TAF expiry, FM covers [start, start + 24h) and settled BECMG
// covers [end, end + 24h) (outOfValidityFMSpan) so reported hazards are retained instead of dropping
// silently to UNKNOWN while preventing a stale expired TAF from persisting indefinitely. At the exact
// 24h cut-off, coverage ends and transitions intentionally from RED to UNKNOWN; clean checks outside
// validity are capped to PURPLE incomplete by EvaluateTafAt and never rate GREEN.
func appendOutOfValiditySegment(
	segments []TafSegment,
	currentState Elements,
	g TafGroup,
	tafValidTo time.Time,
) []TafSegment {
	switch g.Kind {
	case GroupKindFM:
		trimOutOfValiditySegments(segments, g.ValidFromUTC)
		endUTC := tafValidTo
		if !g.ValidFromUTC.Before(endUTC) {
			endUTC = g.ValidFromUTC.Add(outOfValidityFMSpan)
		}
		segments = append(segments, TafSegment{
			Kind:          GroupKindFM,
			StartUTC:      g.ValidFromUTC,
			EndUTC:        endUTC,
			OutOfValidity: true,
			Elements:      cloneElements(g.Elements),
		})
	case GroupKindBECMG:
		before := cloneElements(priorOutOfValidityState(segments, g.ValidFromUTC, currentState))
		trimOutOfValiditySegments(segments, g.ValidFromUTC)
		after := mergeBecmgElements(before, g)
		settledEndUTC := tafValidTo
		if !g.ValidToUTC.Before(settledEndUTC) {
			settledEndUTC = g.ValidToUTC.Add(outOfValidityFMSpan)
		}
		segments = append(segments,
			TafSegment{
				Kind:          GroupKindBECMGTransition,
				StartUTC:      g.ValidFromUTC,
				EndUTC:        g.ValidToUTC,
				OutOfValidity: true,
				Before:        &before,
				Elements:      cloneElements(after),
			},
			TafSegment{
				Kind:          GroupKindBECMG,
				StartUTC:      g.ValidToUTC,
				EndUTC:        settledEndUTC,
				OutOfValidity: true,
				Elements:      cloneElements(after),
			},
		)
	}
	return segments
}

func trimOutOfValiditySegments(segments []TafSegment, cutoff time.Time) {
	for i := range segments {
		if !segments[i].StartUTC.Before(cutoff) {
			segments[i].EndUTC = segments[i].StartUTC
			continue
		}
		if segments[i].EndUTC.After(cutoff) {
			segments[i].EndUTC = cutoff
		}
	}
}

func priorOutOfValidityState(segments []TafSegment, cutoff time.Time, fallback Elements) Elements {
	for i := len(segments) - 1; i >= 0; i-- {
		if !segments[i].StartUTC.After(cutoff) && segments[i].EndUTC.After(cutoff) {
			return segments[i].Elements
		}
	}
	return fallback
}

// EvaluateTafAt evaluates a parsed TAF over [WindowStartUTC, WindowEndUTC] and [CoreStartUTC, CoreEndUTC],
// applying per-check BECMG_TRANSITION, core/outer TEMPO, and PROB30/40 rules.
// in: The TAF report, window bounds, elevation parameters, and explicit thresholds.
func EvaluateTafAt(in TafEvalInput) (TafEvalResult, error) {
	if err := validateTafThresholds(in.Thresholds); err != nil {
		return TafEvalResult{}, err
	}

	timeline, err := BuildTafTimeline(in.Taf)
	if err != nil {
		return TafEvalResult{}, err
	}

	th := in.Thresholds
	outside := in.WindowStartUTC.Before(in.Taf.ValidFromUTC) ||
		in.WindowEndUTC.After(in.Taf.ValidToUTC) ||
		!in.WindowStartUTC.Before(in.Taf.ValidToUTC)

	res := TafEvalResult{
		OutsideValidity: outside,
		Ceiling:         CheckRating{Rating: RatingUnknown},
		Visibility:      CheckRating{Rating: RatingUnknown},
		Thunderstorm:    CheckRating{Rating: RatingUnknown},
		FreezingPrecip:  CheckRating{Rating: RatingUnknown},
		SurfaceWind:     CheckRating{Rating: RatingUnknown},
		GustSpread:      CheckRating{Rating: RatingUnknown},
	}

	hasOutOfValidity := false
	for idx, seg := range timeline {
		if !segmentOverlapsWindow(seg, in.WindowStartUTC, in.WindowEndUTC) {
			continue
		}
		if seg.OutOfValidity {
			hasOutOfValidity = true
		}
		seg.SettledOverlapsCore = nextSettledOverlapsCore(
			timeline,
			idx,
			in.Taf.ValidToUTC,
			in.CoreStartUTC,
			in.CoreEndUTC,
		)
		res.PrevailingSegments = append(res.PrevailingSegments, seg)
		evaluateSegmentInto(&res, seg, seg.SettledOverlapsCore, in, th)
	}

	for _, g := range in.Taf.Groups[1:] {
		if !isOverlayGroup(g.Kind) {
			continue
		}
		if !overlayGroupOverlaps(g, in.Taf.ValidFromUTC, in.Taf.ValidToUTC, in.WindowStartUTC, in.WindowEndUTC) {
			continue
		}
		if g.OutOfValidity || isChangeGroupOutOfValidity(g, in.Taf.ValidFromUTC, in.Taf.ValidToUTC) {
			hasOutOfValidity = true
		}
		res.OverlappingChangeGroups = append(res.OverlappingChangeGroups, g)
		inCore := overlayGroupOverlaps(g, in.Taf.ValidFromUTC, in.Taf.ValidToUTC, in.CoreStartUTC, in.CoreEndUTC)
		evaluateOverlayGroupInto(&res, g, inCore, in, th)
	}

	if outside || hasOutOfValidity {
		capOutsideValidityGreen(&res)
	}

	return res, nil
}

func capOutsideValidityGreen(res *TafEvalResult) {
	capCheckGreenToIncomplete(&res.Ceiling)
	capCheckGreenToIncomplete(&res.Visibility)
	capCheckGreenToIncomplete(&res.Thunderstorm)
	capCheckGreenToIncomplete(&res.FreezingPrecip)
	capCheckGreenToIncomplete(&res.SurfaceWind)
	capCheckGreenToIncomplete(&res.GustSpread)
}

func capCheckGreenToIncomplete(c *CheckRating) {
	if c.Rating != RatingGreen {
		return
	}
	c.Rating = RatingPurple
	c.SubType = SubTypeIncomplete
	c.Basis = ""
	c.OutsideValidityCapped = true
}

func validateTafThresholds(th TafThresholds) error {
	if th.CeilingRedFt <= 0 || th.VisibilityRedM <= 0 {
		return fmt.Errorf("%w: ceiling and visibility red limits must be positive", ErrInvalidThresholds)
	}
	if !isFinitePositive(th.SurfaceWindRedKt) || !isFinitePositive(th.GustSpreadRedKt) {
		return fmt.Errorf(
			"%w: surface wind and gust spread red limits must be finite and positive",
			ErrInvalidThresholds,
		)
	}
	if th.CeilingGreenMinFt < 0 || th.VisibilityGreenMinM < 0 {
		return fmt.Errorf("%w: personal ceiling and visibility limits must be non-negative", ErrInvalidThresholds)
	}
	if !isFiniteNonNegative(th.SurfaceWindGreenMaxKt) || !isFiniteNonNegative(th.GustSpreadGreenMaxKt) {
		return fmt.Errorf("%w: personal wind limits must be finite and non-negative", ErrInvalidThresholds)
	}
	return nil
}

func isFinitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isFiniteNonNegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func evaluateSegmentInto(
	res *TafEvalResult,
	seg TafSegment,
	settledOverlapsCore bool,
	in TafEvalInput,
	th TafThresholds,
) {
	if seg.Kind == GroupKindBECMGTransition && seg.Before != nil {
		if seg.OutOfValidity {
			res.Ceiling = mergeCheck(res.Ceiling, mergeCheck(
				rateCeiling(*seg.Before, in, th, GroupKindBECMGTransition, true),
				rateCeiling(seg.Elements, in, th, GroupKindBECMGTransition, true),
			))
			res.Visibility = mergeCheck(res.Visibility, mergeCheck(
				rateVisibility(*seg.Before, th, GroupKindBECMGTransition, true),
				rateVisibility(seg.Elements, th, GroupKindBECMGTransition, true),
			))
			res.Thunderstorm = mergeCheck(res.Thunderstorm, mergeCheck(
				rateThunderstorm(*seg.Before, GroupKindBECMGTransition),
				rateThunderstorm(seg.Elements, GroupKindBECMGTransition),
			))
			res.FreezingPrecip = mergeCheck(res.FreezingPrecip, mergeCheck(
				rateFreezingPrecip(*seg.Before, GroupKindBECMGTransition),
				rateFreezingPrecip(seg.Elements, GroupKindBECMGTransition),
			))
			res.SurfaceWind = mergeCheck(res.SurfaceWind, mergeCheck(
				rateSurfaceWind(*seg.Before, th, GroupKindBECMGTransition, true),
				rateSurfaceWind(seg.Elements, th, GroupKindBECMGTransition, true),
			))
			res.GustSpread = mergeCheck(res.GustSpread, mergeCheck(
				rateGustSpread(*seg.Before, th, GroupKindBECMGTransition, true),
				rateGustSpread(seg.Elements, th, GroupKindBECMGTransition, true),
			))
			return
		}
		res.Ceiling = mergeCheck(res.Ceiling, resolveBecmgCheck(
			rateCeiling(*seg.Before, in, th, GroupKindBECMGTransition, true),
			rateCeiling(seg.Elements, in, th, GroupKindBECMGTransition, true),
			settledOverlapsCore,
		))
		res.Visibility = mergeCheck(res.Visibility, resolveBecmgCheck(
			rateVisibility(*seg.Before, th, GroupKindBECMGTransition, true),
			rateVisibility(seg.Elements, th, GroupKindBECMGTransition, true),
			settledOverlapsCore,
		))
		res.Thunderstorm = mergeCheck(res.Thunderstorm, resolveBecmgCheck(
			rateThunderstorm(*seg.Before, GroupKindBECMGTransition),
			rateThunderstorm(seg.Elements, GroupKindBECMGTransition),
			settledOverlapsCore,
		))
		res.FreezingPrecip = mergeCheck(res.FreezingPrecip, resolveBecmgCheck(
			rateFreezingPrecip(*seg.Before, GroupKindBECMGTransition),
			rateFreezingPrecip(seg.Elements, GroupKindBECMGTransition),
			settledOverlapsCore,
		))
		res.SurfaceWind = mergeCheck(res.SurfaceWind, resolveBecmgCheck(
			rateSurfaceWind(*seg.Before, th, GroupKindBECMGTransition, true),
			rateSurfaceWind(seg.Elements, th, GroupKindBECMGTransition, true),
			settledOverlapsCore,
		))
		res.GustSpread = mergeCheck(res.GustSpread, resolveBecmgCheck(
			rateGustSpread(*seg.Before, th, GroupKindBECMGTransition, true),
			rateGustSpread(seg.Elements, th, GroupKindBECMGTransition, true),
			settledOverlapsCore,
		))
		return
	}

	res.Ceiling = mergeCheck(res.Ceiling, rateCeiling(seg.Elements, in, th, seg.Kind, true))
	res.Visibility = mergeCheck(res.Visibility, rateVisibility(seg.Elements, th, seg.Kind, true))
	res.Thunderstorm = mergeCheck(res.Thunderstorm, rateThunderstorm(seg.Elements, seg.Kind))
	res.FreezingPrecip = mergeCheck(res.FreezingPrecip, rateFreezingPrecip(seg.Elements, seg.Kind))
	res.SurfaceWind = mergeCheck(res.SurfaceWind, rateSurfaceWind(seg.Elements, th, seg.Kind, true))
	res.GustSpread = mergeCheck(res.GustSpread, rateGustSpread(seg.Elements, th, seg.Kind, true))
}

func evaluateOverlayGroupInto(
	res *TafEvalResult,
	g TafGroup,
	inCore bool,
	in TafEvalInput,
	th TafThresholds,
) {
	isProb := g.Kind == GroupKindPROB30 || g.Kind == GroupKindPROB40 ||
		g.Kind == GroupKindPROB30TEMPO || g.Kind == GroupKindPROB40TEMPO

	if g.HasClouds {
		c := applyOverlayModifier(rateCeiling(g.Elements, in, th, g.Kind, false), g.Kind, isProb, inCore)
		res.Ceiling = mergeOverlayCheck(res.Ceiling, c)
		ts := applyOverlayModifier(rateThunderstorm(g.Elements, g.Kind), g.Kind, isProb, inCore)
		res.Thunderstorm = mergeOverlayCheck(res.Thunderstorm, ts)
	}
	if g.HasVisibility {
		v := applyOverlayModifier(rateVisibility(g.Elements, th, g.Kind, false), g.Kind, isProb, inCore)
		res.Visibility = mergeOverlayCheck(res.Visibility, v)
	}
	if g.HasWeather {
		ts := applyOverlayModifier(rateThunderstorm(g.Elements, g.Kind), g.Kind, isProb, inCore)
		res.Thunderstorm = mergeOverlayCheck(res.Thunderstorm, ts)
		fz := applyOverlayModifier(rateFreezingPrecip(g.Elements, g.Kind), g.Kind, isProb, inCore)
		res.FreezingPrecip = mergeOverlayCheck(res.FreezingPrecip, fz)
	}
	if g.HasWind {
		sw := applyOverlayModifier(rateSurfaceWind(g.Elements, th, g.Kind, false), g.Kind, isProb, inCore)
		res.SurfaceWind = mergeOverlayCheck(res.SurfaceWind, sw)
		gs := applyOverlayModifier(rateGustSpread(g.Elements, th, g.Kind, false), g.Kind, isProb, inCore)
		res.GustSpread = mergeOverlayCheck(res.GustSpread, gs)
	}
}

func resolveBecmgCheck(before, after CheckRating, settledOverlapsCore bool) CheckRating {
	sevBefore := RatingRank(before.Rating)
	sevAfter := RatingRank(after.Rating)

	if sevBefore > sevAfter {
		return before
	}
	if sevAfter == sevBefore {
		return mergeCheck(before, after)
	}
	if !settledOverlapsCore && (after.Rating == RatingRed || after.Rating == RatingAmber) {
		after.Rating = RatingAmber
		after.Basis = BasisPersonal
		after.Callout = calloutBecmgTransition
	}
	return after
}

func applyOverlayModifier(c CheckRating, kind string, isProb, inCore bool) CheckRating {
	if isProb {
		if c.Rating == RatingRed || c.Rating == RatingAmber {
			c.Rating = RatingAmber
			c.Basis = BasisPersonal
			c.Callout = kind
		}
		return c
	}
	if !inCore && c.Rating == RatingRed {
		c.Rating = RatingAmber
		c.Basis = BasisPersonal
		c.Callout = calloutTempoOutsideCore
	}
	return c
}

func rateCeiling(el Elements, in TafEvalInput, th TafThresholds, source string, isPrevailing bool) CheckRating {
	clearOrHasClouds := !isPrevailing || el.CAVOK || el.ClearClouds || len(el.Clouds) > 0
	var (
		rawPtr *int
		adjPtr *int
	)
	if el.CeilingFtAGL != nil {
		rawBase := *el.CeilingFtAGL
		adjusted := rawBase
		if !in.IsOwnStation {
			adjusted = AdjustCeilingForElevation(rawBase, in.StationElevFt, in.FieldElevFt)
		}
		rawPtr = &rawBase
		adjPtr = &adjusted
	}

	c := RateCeilingFt(adjPtr, el.CeilingUnknown, clearOrHasClouds, th.CeilingGreenMinFt, th.CeilingRedFt)
	c.SourceGroup = source
	c.RawBaseAtStationFt = rawPtr
	return c
}

func rateVisibility(el Elements, th TafThresholds, source string, isPrevailing bool) CheckRating {
	if el.VisibilityM == nil {
		if el.VisibilityUnknown || (isPrevailing && !el.CAVOK) {
			return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
		}
		return CheckRating{Rating: RatingGreen, Basis: BasisPersonal, SourceGroup: source}
	}
	vis := *el.VisibilityM
	c := CheckRating{SourceGroup: source, VisibilityM: &vis}
	switch {
	case vis < th.VisibilityRedM:
		c.Rating = RatingRed
		c.Basis = BasisLegal
	case vis < th.VisibilityGreenMinM:
		c.Rating = RatingAmber
		c.Basis = BasisPersonal
	default:
		c.Rating = RatingGreen
		c.Basis = BasisPersonal
	}
	if el.VisibilityUnknown && c.Rating == RatingGreen {
		c.Rating = RatingPurple
		c.SubType = SubTypeIncomplete
		c.Basis = ""
	}
	return c
}

func rateThunderstorm(el Elements, source string) CheckRating {
	if el.HasTS || el.HasCB {
		return CheckRating{Rating: RatingRed, Basis: BasisSafety, SourceGroup: source}
	}
	if el.HasVCTS {
		return CheckRating{Rating: RatingAmber, Basis: BasisPersonal, SourceGroup: source}
	}
	if el.WeatherUnknown {
		return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
	}
	return CheckRating{Rating: RatingGreen, Basis: BasisPersonal, SourceGroup: source}
}

func rateFreezingPrecip(el Elements, source string) CheckRating {
	if el.HasFreezingPrecip {
		return CheckRating{Rating: RatingRed, Basis: BasisAircraft, SourceGroup: source}
	}
	if el.WeatherUnknown {
		return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
	}
	return CheckRating{Rating: RatingGreen, Basis: BasisPersonal, SourceGroup: source}
}

func rateSurfaceWind(el Elements, th TafThresholds, source string, isPrevailing bool) CheckRating {
	if el.Wind == nil {
		if isPrevailing {
			return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
		}
		return CheckRating{Rating: RatingGreen, Basis: BasisPersonal, SourceGroup: source}
	}

	readings := el.Wind.AllReadings()
	best := CheckRating{Rating: RatingUnknown}
	for _, w := range readings {
		best = mergeCheck(best, rateSingleSurfaceWind(w, th, source))
	}
	return best
}

func rateSingleSurfaceWind(w Wind, th TafThresholds, source string) CheckRating {
	hasSteady := w.SpeedKt != nil && !math.IsNaN(*w.SpeedKt)
	hasGust := w.GustKt != nil && !math.IsNaN(*w.GustKt)
	if !hasSteady && !hasGust {
		return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
	}

	var sw float64
	if hasSteady {
		sw = *w.SpeedKt
	}
	if hasGust && (!hasSteady || *w.GustKt > sw) {
		sw = *w.GustKt
	}

	c := CheckRating{SourceGroup: source, SurfaceWindKt: &sw}
	switch {
	case sw > th.SurfaceWindRedKt+floatEps:
		c.Rating = RatingRed
		c.Basis = BasisSafety
	case exceedsSurfaceWindPersonal(sw, th.SurfaceWindGreenMaxKt):
		c.Rating = RatingAmber
		c.Basis = BasisPersonal
	default:
		c.Rating = RatingGreen
		c.Basis = BasisPersonal
	}
	if (!hasSteady || w.DirectionUnknown || w.SpeedUnknown) && c.Rating == RatingGreen {
		c.Rating = RatingPurple
		c.SubType = SubTypeIncomplete
		c.Basis = ""
	}
	return c
}

func exceedsSurfaceWindPersonal(sw, limit float64) bool {
	if limit <= floatEps {
		return sw > floatEps
	}
	return sw >= limit-floatEps
}

func rateGustSpread(el Elements, th TafThresholds, source string, isPrevailing bool) CheckRating {
	if el.Wind == nil {
		if isPrevailing {
			return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
		}
		return CheckRating{Rating: RatingGreen, Basis: BasisPersonal, SourceGroup: source}
	}

	readings := el.Wind.AllReadings()
	best := CheckRating{Rating: RatingUnknown}
	for _, w := range readings {
		best = mergeCheck(best, rateSingleGustSpread(w, th, source))
	}
	return best
}

func rateSingleGustSpread(w Wind, th TafThresholds, source string) CheckRating {
	if w.SpeedKt == nil || math.IsNaN(*w.SpeedKt) {
		return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
	}
	if w.GustKt == nil || math.IsNaN(*w.GustKt) {
		if w.DirectionUnknown || w.SpeedUnknown {
			return CheckRating{Rating: RatingPurple, SubType: SubTypeIncomplete, SourceGroup: source}
		}
		return CheckRating{Rating: RatingGreen, Basis: BasisPersonal, SourceGroup: source}
	}
	gs := math.Max(0, *w.GustKt-*w.SpeedKt)
	c := CheckRating{SourceGroup: source, GustSpreadKt: &gs}
	switch {
	case gs > th.GustSpreadRedKt+floatEps:
		c.Rating = RatingRed
		c.Basis = BasisSafety
	case gs > th.GustSpreadGreenMaxKt+floatEps:
		c.Rating = RatingAmber
		c.Basis = BasisPersonal
	default:
		c.Rating = RatingGreen
		c.Basis = BasisPersonal
	}
	if (w.DirectionUnknown || w.SpeedUnknown) && c.Rating == RatingGreen {
		c.Rating = RatingPurple
		c.SubType = SubTypeIncomplete
		c.Basis = ""
	}
	return c
}

func mergeBecmgElements(before Elements, g TafGroup) Elements {
	after := cloneElements(before)
	// nothing in a change group ends a wind shear
	after.WindShear = append(after.WindShear, g.Elements.WindShear...)
	if g.Elements.CAVOK {
		applyCAVOK(&after)
		if g.HasWind {
			after.Wind = cloneWind(g.Elements.Wind)
		}
		return after
	}
	if g.HasWind {
		after.Wind = cloneWind(g.Elements.Wind)
	}
	if g.HasVisibility {
		if after.CAVOK && !g.HasClouds {
			after.ClearClouds = true
		}
		after.CAVOK = false
		after.VisibilityM = cloneIntPtr(g.Elements.VisibilityM)
		after.Is10KmPlus = g.Elements.Is10KmPlus
		after.VisibilityUnknown = g.Elements.VisibilityUnknown
		if !g.HasWeather && after.VisibilityM != nil && *after.VisibilityM >= visClearObscMeters {
			clearObscurations(&after)
		}
	}
	if g.HasWeather {
		if g.Elements.NSW {
			clearWeather(&after)
		} else {
			after.NSW = false
			after.WeatherUnknown = g.Elements.WeatherUnknown
			after.Weather = slices.Clone(g.Elements.Weather)
			after.HasTS = g.Elements.HasTS
			after.HasVCTS = g.Elements.HasVCTS
			after.HasFreezingPrecip = g.Elements.HasFreezingPrecip
			after.HasFG = g.Elements.HasFG
			after.HasBR = g.Elements.HasBR
		}
	}
	if g.HasClouds {
		after.CAVOK = false
		after.Clouds = slices.Clone(g.Elements.Clouds)
		after.VerticalVisibilityFt = cloneIntPtr(g.Elements.VerticalVisibilityFt)
		after.CeilingFtAGL = cloneIntPtr(g.Elements.CeilingFtAGL)
		after.CeilingUnknown = g.Elements.CeilingUnknown
		after.HasCB = g.Elements.HasCB
		after.HasTCU = g.Elements.HasTCU
		after.ClearClouds = g.Elements.ClearClouds
	}
	return after
}

func clearWeather(el *Elements) {
	el.NSW = true
	el.WeatherUnknown = false
	el.Weather = nil
	el.HasTS = false
	el.HasVCTS = false
	el.HasFreezingPrecip = false
	el.HasFG = false
	el.HasBR = false
}

func clearObscurations(el *Elements) {
	el.HasFG = false
	el.HasBR = false
}

func nextSettledOverlapsCore(
	timeline []TafSegment,
	idx int,
	tafValidTo time.Time,
	coreStart, coreEnd time.Time,
) bool {
	if idx+1 < len(timeline) {
		next := timeline[idx+1]
		if next.Kind == GroupKindBECMG {
			return IntervalsOverlap(next.StartUTC, next.EndUTC, coreStart, coreEnd)
		}
		if !next.StartUTC.After(timeline[idx].EndUTC) {
			return false
		}
	}
	seg := timeline[idx]
	if seg.Kind == GroupKindBECMGTransition && !seg.OutOfValidity && !seg.EndUTC.Before(tafValidTo) {
		return coreEnd.After(seg.EndUTC)
	}
	return false
}

func pruneEmptySegments(segs []TafSegment) []TafSegment {
	out := make([]TafSegment, 0, len(segs))
	for _, s := range segs {
		if s.EndUTC.After(s.StartUTC) {
			out = append(out, s)
		}
	}
	return out
}

func isOverlayGroup(kind string) bool {
	switch kind {
	case GroupKindTEMPO, GroupKindPROB30, GroupKindPROB40, GroupKindPROB30TEMPO, GroupKindPROB40TEMPO:
		return true
	default:
		return false
	}
}

func segmentOverlapsWindow(seg TafSegment, winStart, winEnd time.Time) bool {
	if seg.OutOfValidity {
		return IntervalsOverlapOutOfValidity(seg.StartUTC, seg.EndUTC, winStart, winEnd)
	}
	return IntervalsOverlap(seg.StartUTC, seg.EndUTC, winStart, winEnd)
}

func overlayGroupOverlaps(g TafGroup, validFrom, validTo, start, end time.Time) bool {
	if g.OutOfValidity || isChangeGroupOutOfValidity(g, validFrom, validTo) {
		return IntervalsOverlapOutOfValidity(g.ValidFromUTC, g.ValidToUTC, start, end)
	}
	return IntervalsOverlap(g.ValidFromUTC, g.ValidToUTC, start, end)
}

// IntervalsOverlap reports whether two time ranges overlap. An empty second range is a point in time.
// aStart: Start of the first range.
// aEnd: End of the first range.
// bStart: Start of the second range.
// bEnd: End of the second range.
func IntervalsOverlap(aStart, aEnd, bStart, bEnd time.Time) bool {
	if bStart.Equal(bEnd) {
		return !bStart.Before(aStart) && bStart.Before(aEnd)
	}
	return aStart.Before(bEnd) && aEnd.After(bStart)
}

// IntervalsOverlapOutOfValidity is IntervalsOverlap for a change group outside the validity of its TAF: it also
// counts when it starts where the second range ends, and an empty first range on either end of it.
// aStart: Start of the change group.
// aEnd: End of the change group.
// bStart: Start of the second range.
// bEnd: End of the second range.
func IntervalsOverlapOutOfValidity(aStart, aEnd, bStart, bEnd time.Time) bool {
	if aStart.Equal(aEnd) {
		return !aStart.Before(bStart) && !aStart.After(bEnd)
	}
	return !aStart.After(bEnd) && aEnd.After(bStart)
}

func mergeOverlayCheck(curr, cand CheckRating) CheckRating {
	if curr.Rating == RatingUnknown && cand.Rating == RatingGreen {
		return curr
	}
	return mergeCheck(curr, cand)
}

func mergeCheck(a, b CheckRating) CheckRating {
	sa := RatingRank(a.Rating)
	sb := RatingRank(b.Rating)
	if sb > sa {
		return b
	}
	if sb < sa {
		return a
	}
	out := a
	if isNumericallyWorse(b, a) {
		out = b
	}
	if out.Rating == RatingPurple {
		out.CeilingUnknown = a.CeilingUnknown || b.CeilingUnknown
	}
	return out
}

// isNumericallyWorse compares two ratings of one check with the same rank. A value is worse than none, as CAVOK
// next to BKN030 has no ceiling.
func isNumericallyWorse(cand, curr CheckRating) bool {
	switch {
	case cand.AdjustedCeilingFt != nil:
		return curr.AdjustedCeilingFt == nil || *cand.AdjustedCeilingFt < *curr.AdjustedCeilingFt
	case cand.VisibilityM != nil:
		return curr.VisibilityM == nil || *cand.VisibilityM < *curr.VisibilityM
	case cand.SurfaceWindKt != nil:
		return curr.SurfaceWindKt == nil || *cand.SurfaceWindKt > *curr.SurfaceWindKt
	case cand.GustSpreadKt != nil:
		return curr.GustSpreadKt == nil || *cand.GustSpreadKt > *curr.GustSpreadKt
	default:
		return false
	}
}

func cloneElements(el Elements) Elements {
	out := el
	out.Wind = cloneWind(el.Wind)
	out.VisibilityM = cloneIntPtr(el.VisibilityM)
	out.VerticalVisibilityFt = cloneIntPtr(el.VerticalVisibilityFt)
	out.CeilingFtAGL = cloneIntPtr(el.CeilingFtAGL)
	out.Weather = slices.Clone(el.Weather)
	out.Clouds = slices.Clone(el.Clouds)
	out.WindShear = slices.Clone(el.WindShear)
	return out
}

func cloneWind(w *Wind) *Wind {
	if w == nil {
		return nil
	}
	cp := cloneWindSingle(w)
	if len(w.ConflictingWinds) > 0 {
		cp.ConflictingWinds = make([]Wind, len(w.ConflictingWinds))
		for i := range w.ConflictingWinds {
			cp.ConflictingWinds[i] = *cloneWindSingle(&w.ConflictingWinds[i])
		}
	}
	return cp
}

func cloneWindSingle(w *Wind) *Wind {
	if w == nil {
		return nil
	}
	cp := *w
	cp.ConflictingWinds = nil
	cp.DirectionDeg = cloneIntPtr(w.DirectionDeg)
	cp.VarFromDeg = cloneIntPtr(w.VarFromDeg)
	cp.VarToDeg = cloneIntPtr(w.VarToDeg)
	cp.ExtraVarRanges = slices.Clone(w.ExtraVarRanges)
	cp.SpeedKt = cloneFloatPtr(w.SpeedKt)
	cp.GustKt = cloneFloatPtr(w.GustKt)
	cp.RawSpeed = cloneFloatPtr(w.RawSpeed)
	cp.RawGust = cloneFloatPtr(w.RawGust)
	return &cp
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
