package crosswind

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

type windCaseState struct {
	chosenRunway     Runway
	chosenComponents ComponentValues
	chosenAssumed    string
	// worstEvals holds for each runway end its worst rating and components across all winds
	worstEvals       []RunwayEvaluation
	governingWind    *WindInput
	governingTWDesig string
	governingTWComp  ComponentValues
	governingSWKt    float64
	governingGSKt    float64
	earliestStale    *time.Time
	mergedXW         CheckResult
	mergedTW         CheckResult
	mergedSW         CheckResult
	mergedGS         CheckResult
}

// Evaluate filters eligible runways, runs analytical worst-case sweeps, applies boundary and tie-breaker rules,
// and aggregates all active wind inputs into deterministic wind check results.
// in: The aerodrome runways, wind cases, optional aircraft limits, fixed limits, and personal minima.
func Evaluate(in EvalInput) (EvalResult, error) {
	if !validFixedLimits(in.Fixed) {
		return EvalResult{}, fmt.Errorf("%w: fixed red wind limits must be finite and positive", ErrInvalidLimits)
	}

	eligible := filterEligibleRunways(in.Runways)
	notes := collectEstimatedNotes(in.AerodromeICAO, eligible)
	notChecked := collectAircraftNotChecked(in.Aircraft)

	if len(eligible) == 0 {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   "eligible runway",
			Reason: notCheckedMissing,
		})
		return unknownEvalResult("no eligible open normal runways", notes, notChecked), nil
	}

	if !validLimits(in.Aircraft, in.Personal) {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   "wind limits",
			Reason: notCheckedMissing,
		})
		return unknownEvalResult("invalid non-finite wind limits", notes, notChecked), nil
	}

	validCases, missingWind := filterValidWindCases(in.WindCases)
	if len(validCases) == 0 {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   "surface wind",
			Reason: notCheckedMissing,
		})
		return unknownEvalResult("wind unavailable; check manually", notes, notChecked), nil
	}
	if missingWind {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   "surface wind (partial station gap)",
			Reason: notCheckedMissing,
		})
	}

	distantOnly := allDistant(validCases)
	distantName := distantStationName(validCases)
	if distantOnly {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   fmt.Sprintf("nearby wind station (%s only)", distantName),
			Reason: notCheckedDistant,
		})
	}

	return evaluateWindCases(
		in.AerodromeICAO,
		eligible,
		validCases,
		in.Aircraft,
		in.Fixed,
		in.Personal,
		distantOnly,
		distantName,
		missingWind,
		notes,
		notChecked,
	), nil
}

func collectAircraftNotChecked(aircraft *AircraftLimits) []NotCheckedItem {
	notChecked := make([]NotCheckedItem, 0)
	if aircraft == nil {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   "aircraft crosswind limit",
			Reason: notCheckedNotProv,
		})
	} else if aircraft.Unverified {
		notChecked = append(notChecked, NotCheckedItem{
			Item:   "aircraft crosswind limit (unverified profile)",
			Reason: notCheckedMissing,
		})
	}
	return notChecked
}

func evaluateWindCases(
	aerodromeICAO string,
	eligible []Runway,
	cases []WindInput,
	aircraft *AircraftLimits,
	fixed FixedLimits,
	personal PersonalMinima,
	distantOnly bool,
	distantName string,
	missingWind bool,
	notes []AwarenessNote,
	notChecked []NotCheckedItem,
) EvalResult {
	unverified := aircraft != nil && aircraft.Unverified
	st := windCaseState{
		mergedXW: CheckResult{Rating: RatingUnknown},
		mergedTW: CheckResult{Rating: RatingUnknown},
		mergedSW: CheckResult{Rating: RatingUnknown},
		mergedGS: CheckResult{Rating: RatingUnknown},
	}

	for _, wc := range cases {
		foldWindCase(&st, eligible, wc, aircraft, fixed, personal, unverified)
	}
	applyPostMergeCaps(&st, aerodromeICAO, unverified, distantOnly, distantName, missingWind)

	return EvalResult{
		ChosenDesignator:            st.chosenRunway.Designator,
		HeadingTrueDeg:              *st.chosenRunway.TrueHeading,
		HeadingSource:               st.chosenRunway.HeadingSource,
		AssumedReason:               st.chosenAssumed,
		Components:                  st.chosenComponents,
		GoverningWind:               st.governingWind,
		GoverningTailwindDesignator: st.governingTWDesig,
		GoverningTailwindComponents: st.governingTWComp,
		GoverningSurfaceWindKt:      st.governingSWKt,
		GoverningGustSpreadKt:       st.governingGSKt,
		RunwayEvaluations:           applyUnverifiedToRunwayEvals(st.worstEvals, unverified),
		Crosswind:                   st.mergedXW,
		Tailwind:                    st.mergedTW,
		SurfaceWind:                 st.mergedSW,
		GustSpread:                  st.mergedGS,
		StaleAt:                     st.earliestStale,
		Notes:                       notes,
		NotChecked:                  notChecked,
	}
}

func foldWindCase(
	st *windCaseState,
	eligible []Runway,
	wc WindInput,
	aircraft *AircraftLimits,
	fixed FixedLimits,
	personal PersonalMinima,
	unverified bool,
) {
	st.earliestStale = minTimePtr(st.earliestStale, wc.StaleAt)
	readings := allGroupReadings(wc)
	evals := evaluateAllRunways(eligible, readings, aircraft, fixed, personal)
	st.worstEvals = mergeRunwayEvals(st.worstEvals, evals)
	best, assumed := selectBestRunway(evals, wc)

	xw := applyWindowModifier(best.Crosswind, wc.SourceKind)
	if unverified {
		xw = applyUnverifiedAircraftCap(xw)
	}
	tw := applyWindowModifier(best.Tailwind, wc.SourceKind)
	swRaw, swVal, gsRaw, gsVal := evaluateGroupScalarChecks(readings, fixed, personal)
	sw := applyWindowModifier(swRaw, wc.SourceKind)
	gs := applyWindowModifier(gsRaw, wc.SourceKind)

	var xwWon, twWon, swWon, gsWon bool
	st.mergedXW, xwWon = mergeCheckResult(st.mergedXW, xw)
	st.mergedTW, twWon = mergeCheckResult(st.mergedTW, tw)
	st.mergedSW, swWon = mergeCheckResult(st.mergedSW, sw)
	st.mergedGS, gsWon = mergeCheckResult(st.mergedGS, gs)

	if xwWon {
		st.chosenRunway = best.Runway
		st.chosenComponents = best.Components
		st.chosenAssumed = assumed
		cp := wc
		st.governingWind = &cp
	}
	if twWon {
		st.governingTWDesig = best.Runway.Designator
		st.governingTWComp = best.Components
	}
	if swWon {
		st.governingSWKt = swVal
	}
	if gsWon {
		st.governingGSKt = gsVal
	}
}

// mergeRunwayEvals keeps for each runway end the worse of two evaluations of the same runways in the same order.
func mergeRunwayEvals(worst, evals []RunwayEvaluation) []RunwayEvaluation {
	if worst == nil {
		return slices.Clone(evals)
	}
	for i := range worst {
		worst[i].Crosswind, _ = mergeCheckResult(worst[i].Crosswind, evals[i].Crosswind)
		worst[i].Tailwind, _ = mergeCheckResult(worst[i].Tailwind, evals[i].Tailwind)
		worst[i].Components = mergeComponentValues(worst[i].Components, evals[i].Components, true)
	}
	return worst
}

func applyPostMergeCaps(
	st *windCaseState,
	aerodromeICAO string,
	unverified, distantOnly bool,
	distantName string,
	missingWind bool,
) {
	if unverified {
		st.mergedXW = applyUnverifiedAircraftCap(st.mergedXW)
	}
	if distantOnly {
		st.mergedXW = applyDistantCap(st.mergedXW, distantName, aerodromeICAO)
		st.mergedTW = applyDistantCap(st.mergedTW, distantName, aerodromeICAO)
		st.mergedSW = applyDistantCap(st.mergedSW, distantName, aerodromeICAO)
		st.mergedGS = applyDistantCap(st.mergedGS, distantName, aerodromeICAO)
	}
	if missingWind {
		st.mergedXW = applyPartialWindGapCap(st.mergedXW)
		st.mergedTW = applyPartialWindGapCap(st.mergedTW)
		st.mergedSW = applyPartialWindGapCap(st.mergedSW)
		st.mergedGS = applyPartialWindGapCap(st.mergedGS)
	}
}

// WorsenRunwayEnds folds further winds into the runway ends of res, which only worsens an end. The checks and the
// chosen runway stay, and an incomplete rating of an end counts for nothing.
// res: The result whose runway ends take the further winds.
// in: The aerodrome runways and limits which gave res, with the further wind cases.
func WorsenRunwayEnds(res *EvalResult, in EvalInput) error {
	if len(res.RunwayEvaluations) == 0 || len(in.WindCases) == 0 {
		return nil
	}
	further, err := Evaluate(in)
	if err != nil {
		return err
	}
	if len(further.RunwayEvaluations) == 0 {
		return nil
	}
	for i := range further.RunwayEvaluations {
		rating := &further.RunwayEvaluations[i].Crosswind
		if rating.Rating == RatingPurple && rating.SubType == SubTypeIncomplete {
			*rating = res.RunwayEvaluations[i].Crosswind
		}
	}
	res.RunwayEvaluations = mergeRunwayEvals(slices.Clone(res.RunwayEvaluations), further.RunwayEvaluations)
	return nil
}

func applyUnverifiedToRunwayEvals(evals []RunwayEvaluation, unverified bool) []RunwayEvaluation {
	if !unverified {
		return evals
	}
	out := make([]RunwayEvaluation, len(evals))
	for i, ev := range evals {
		ev.Crosswind = applyUnverifiedAircraftCap(ev.Crosswind)
		out[i] = ev
	}
	return out
}

func validFixedLimits(fixed FixedLimits) bool {
	return isFinite(fixed.TailwindRedKt) && fixed.TailwindRedKt > 0 &&
		isFinite(fixed.SurfaceWindRedKt) && fixed.SurfaceWindRedKt > 0 &&
		isFinite(fixed.GustSpreadRedKt) && fixed.GustSpreadRedKt > 0 &&
		isFinite(fixed.AircraftCrosswindRedMarginKt) && fixed.AircraftCrosswindRedMarginKt > 0
}

func validLimits(aircraft *AircraftLimits, personal PersonalMinima) bool {
	if !isFinite(personal.CrosswindGreenMaxKt) || personal.CrosswindGreenMaxKt < 0 ||
		!isFinite(personal.TailwindGreenMaxKt) || personal.TailwindGreenMaxKt < 0 ||
		!isFinite(personal.SurfaceWindGreenMaxKt) || personal.SurfaceWindGreenMaxKt < 0 ||
		!isFinite(personal.GustSpreadGreenMaxKt) || personal.GustSpreadGreenMaxKt < 0 {
		return false
	}
	if aircraft != nil {
		if !isFinite(aircraft.MaxDemonstratedCrosswindKt) || aircraft.MaxDemonstratedCrosswindKt <= 0 {
			return false
		}
	}
	return true
}

func filterEligibleRunways(runways []Runway) []Runway {
	out := make([]Runway, 0, len(runways))
	for _, r := range runways {
		if r.Status != RunwayStatusOpen || r.Usage != RunwayUsageNormal {
			continue
		}
		if r.TrueHeading == nil || !isFinite(*r.TrueHeading) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func allGroupReadings(wc WindInput) []WindInput {
	primary := wc
	primary.ConflictingReadings = nil
	if len(wc.ConflictingReadings) == 0 {
		return []WindInput{primary}
	}
	out := make([]WindInput, 0, 1+len(wc.ConflictingReadings))
	out = append(out, primary)
	out = append(out, wc.ConflictingReadings...)
	return out
}

func filterValidWindCases(cases []WindInput) ([]WindInput, bool) {
	out := make([]WindInput, 0, len(cases))
	missing := false
	for _, wc := range cases {
		packed, groupMissing, ok := filterValidWindGroup(wc)
		if groupMissing {
			missing = true
		}
		if ok {
			out = append(out, packed)
		}
	}
	return out, missing
}

func filterValidWindGroup(wc WindInput) (WindInput, bool, bool) {
	readings := allGroupReadings(wc)
	valid := make([]WindInput, 0, len(readings))
	missing := false
	for _, rd := range readings {
		if !isValidWindInput(rd) {
			missing = true
			continue
		}
		if rd.SpeedKt == nil {
			// gust-only wind input keeps gust hazards while capping green at incomplete
			missing = true
		}
		valid = append(valid, rd)
	}
	if len(valid) == 0 {
		return WindInput{}, true, false
	}
	packed := valid[0]
	if len(valid) > 1 {
		packed.ConflictingReadings = valid[1:]
	}
	return packed, missing, true
}

func isValidWindInput(wc WindInput) bool {
	if wc.SpeedKt == nil && wc.GustKt == nil {
		return false
	}
	if wc.SpeedKt != nil && (!isFinite(*wc.SpeedKt) || *wc.SpeedKt < 0) {
		return false
	}
	if wc.GustKt != nil && (!isFinite(*wc.GustKt) || *wc.GustKt < 0) {
		return false
	}
	if wc.DirTrueDeg != nil && !isFinite(*wc.DirTrueDeg) {
		return false
	}
	if wc.VarFromDeg != nil && !isFinite(*wc.VarFromDeg) {
		return false
	}
	if wc.VarToDeg != nil && !isFinite(*wc.VarToDeg) {
		return false
	}
	for _, rng := range wc.ExtraVarRanges {
		if !isFinite(rng[0]) || !isFinite(rng[1]) {
			return false
		}
	}
	return true
}

func collectEstimatedNotes(aerodromeICAO string, eligible []Runway) []AwarenessNote {
	notes := make([]AwarenessNote, 0)
	for _, r := range eligible {
		if r.HeadingSource != HeadingSourceEstimated || r.TrueHeading == nil {
			continue
		}
		notes = append(notes, AwarenessNote{
			NoteID: NoteIDEstimatedHeading,
			Reason: fmt.Sprintf(
				"Runway direction estimated: %s RWY %s %.0f deg T (+/-%.0f deg band)",
				aerodromeICAO,
				r.Designator,
				*r.TrueHeading,
				EstimatedHeadingUncertaintyDeg,
			),
			Designator:        r.Designator,
			NominalHeadingDeg: *r.TrueHeading,
			BandDeg:           EstimatedHeadingUncertaintyDeg,
		})
	}
	return notes
}

func evaluateAllRunways(
	eligible []Runway,
	readings []WindInput,
	aircraft *AircraftLimits,
	fixed FixedLimits,
	personal PersonalMinima,
) []RunwayEvaluation {
	evals := make([]RunwayEvaluation, 0, len(eligible))
	for _, r := range eligible {
		evals = append(evals, evaluateRunwayForGroup(r, readings, aircraft, fixed, personal))
	}
	return evals
}

func evaluateRunwayForGroup(
	r Runway,
	readings []WindInput,
	aircraft *AircraftLimits,
	fixed FixedLimits,
	personal PersonalMinima,
) RunwayEvaluation {
	uncertainty := 0.0
	if r.HeadingSource == HeadingSourceEstimated {
		uncertainty = EstimatedHeadingUncertaintyDeg
	}
	var (
		mergedComp ComponentValues
		hasComp    bool
	)
	bestXW := CheckResult{Rating: RatingUnknown}
	bestTW := CheckResult{Rating: RatingUnknown}

	for _, rd := range readings {
		comp := computeSweepComponents(rd, *r.TrueHeading, uncertainty)
		xw := rateCrosswind(
			comp,
			aircraft,
			fixed.AircraftCrosswindRedMarginKt,
			personal.CrosswindGreenMaxKt,
			r.Designator,
			rd,
		)
		tw := rateTailwind(comp, personal.TailwindGreenMaxKt, fixed.TailwindRedKt, r.Designator, rd)
		bestXW, _ = mergeCheckResult(bestXW, xw)
		bestTW, _ = mergeCheckResult(bestTW, tw)
		mergedComp = mergeComponentValues(mergedComp, comp, hasComp)
		hasComp = true
	}
	return RunwayEvaluation{
		Runway:     r,
		Components: mergedComp,
		Crosswind:  bestXW,
		Tailwind:   bestTW,
	}
}

func mergeComponentValues(a, b ComponentValues, hasA bool) ComponentValues {
	if !hasA {
		return b
	}
	out := a
	out.SteadyUnknown = a.SteadyUnknown && b.SteadyUnknown
	if b.SteadyCrosswindKt > out.SteadyCrosswindKt+trigEpsilon {
		out.SteadyCrosswindKt = b.SteadyCrosswindKt
		out.CrosswindDisplayKt = b.CrosswindDisplayKt
		out.CrosswindSide = b.CrosswindSide
	} else if math.Abs(b.SteadyCrosswindKt-out.SteadyCrosswindKt) <= trigEpsilon &&
		b.CrosswindSide != out.CrosswindSide {
		out.CrosswindSide = sideNone
	}
	out.GustCrosswindKt, out.GustCrosswindDisplayKt = maxGustPair(
		out.GustCrosswindKt, out.GustCrosswindDisplayKt, b.GustCrosswindKt, b.GustCrosswindDisplayKt,
	)
	if b.SteadyTailwindKt > out.SteadyTailwindKt {
		out.SteadyTailwindKt = b.SteadyTailwindKt
		out.TailwindDisplayKt = b.TailwindDisplayKt
	}
	out.GustTailwindKt, out.GustTailwindDisplayKt = maxGustPair(
		out.GustTailwindKt, out.GustTailwindDisplayKt, b.GustTailwindKt, b.GustTailwindDisplayKt,
	)
	if b.SteadyHeadwindKt < out.SteadyHeadwindKt {
		out.SteadyHeadwindKt = b.SteadyHeadwindKt
		out.HeadwindDisplayKt = b.HeadwindDisplayKt
	}
	if b.SurfaceWindKt > out.SurfaceWindKt {
		out.SurfaceWindKt = b.SurfaceWindKt
	}
	if b.GustSpreadKt > out.GustSpreadKt {
		out.GustSpreadKt = b.GustSpreadKt
	}
	return out
}

func maxGustPair(aVal *float64, aDisp *int, bVal *float64, bDisp *int) (*float64, *int) {
	if bVal == nil {
		return aVal, aDisp
	}
	if aVal == nil || *bVal > *aVal {
		return bVal, bDisp
	}
	return aVal, aDisp
}

func evaluateGroupScalarChecks(
	readings []WindInput,
	fixed FixedLimits,
	personal PersonalMinima,
) (CheckResult, float64, CheckResult, float64) {
	bestSW := CheckResult{Rating: RatingUnknown}
	bestGS := CheckResult{Rating: RatingUnknown}
	bestSWVal := 0.0
	bestGSVal := 0.0

	for _, rd := range readings {
		swVal, gsVal := scalarWindValues(rd)
		sw := rateSurfaceWind(swVal, personal.SurfaceWindGreenMaxKt, fixed.SurfaceWindRedKt, rd)
		gs := rateGustSpread(gsVal, personal.GustSpreadGreenMaxKt, fixed.GustSpreadRedKt, rd)
		var swWon, gsWon bool
		bestSW, swWon = mergeCheckResult(bestSW, sw)
		bestGS, gsWon = mergeCheckResult(bestGS, gs)
		if swWon {
			bestSWVal = swVal
		}
		if gsWon {
			bestGSVal = gsVal
		}
	}
	return bestSW, bestSWVal, bestGS, bestGSVal
}

func scalarWindValues(wc WindInput) (float64, float64) {
	hasSteady := wc.SpeedKt != nil
	speed := 0.0
	if hasSteady {
		speed = *wc.SpeedKt
	}
	surfaceWind := speed
	gustSpread := 0.0
	if wc.GustKt != nil {
		if !hasSteady || *wc.GustKt > surfaceWind {
			surfaceWind = *wc.GustKt
		}
		if hasSteady && *wc.GustKt > speed {
			gustSpread = *wc.GustKt - speed
		}
	}
	return surfaceWind, gustSpread
}

func rateCrosswind(
	comp ComponentValues,
	aircraft *AircraftLimits,
	redMarginKt float64,
	personalMaxKt float64,
	designator string,
	wc WindInput,
) CheckResult {
	base := CheckResult{
		ValueKt:         effectiveCrosswind(comp),
		StationICAO:     wc.StationICAO,
		StationCategory: wc.StationCategory,
		SourceKind:      wc.SourceKind,
		Period:          wc.Period,
	}

	if aircraft == nil {
		return applyDirectionUnknownCap(rateCrosswindNoAircraft(base, comp, personalMaxKt, designator), wc)
	}

	redLimit := math.Max(0, aircraft.MaxDemonstratedCrosswindKt-redMarginKt)
	if comp.SteadyUnknown || wc.SpeedKt == nil {
		return rateCrosswindSteadyUnknown(base, comp, redLimit, personalMaxKt, designator)
	}

	steady := comp.SteadyCrosswindKt
	hasGust := comp.GustCrosswindKt != nil
	gust := 0.0
	if hasGust {
		gust = *comp.GustCrosswindKt
	}

	var res CheckResult
	switch {
	case gteWithEps(steady, redLimit):
		res = base
		res.Rating = RatingRed
		res.Basis = BasisAircraft
		res.Reason = fmt.Sprintf("XW %d kt RWY %s >= %.1f kt aircraft limit",
			comp.CrosswindDisplayKt, designator, redLimit)
	case exceedsPersonalUpper(steady, personalMaxKt):
		res = base
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		if hasGust && gteWithEps(gust, redLimit) {
			res.ExceedsRed = true
			res.Reason = fmt.Sprintf(
				"XW steady %d kt >= %.1f kt personal limit, gusts %d kt >= %.1f kt aircraft RED limit on RWY %s",
				comp.CrosswindDisplayKt, personalMaxKt, *comp.GustCrosswindDisplayKt, redLimit, designator,
			)
		} else {
			res.Reason = fmt.Sprintf("XW %d kt RWY %s >= %.1f kt personal limit",
				comp.CrosswindDisplayKt, designator, personalMaxKt)
		}
	case hasGust && gteWithEps(gust, redLimit):
		res = base
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisAircraft
		res.ExceedsRed = true
		res.Reason = fmt.Sprintf("XW steady %d kt OK, gusts %d kt >= %.1f kt aircraft RED limit on RWY %s",
			comp.CrosswindDisplayKt, *comp.GustCrosswindDisplayKt, redLimit, designator)
	case hasGust && exceedsPersonalUpper(gust, personalMaxKt):
		res = base
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("XW steady %d kt OK, gusts %d kt >= %.1f kt personal limit on RWY %s",
			comp.CrosswindDisplayKt, *comp.GustCrosswindDisplayKt, personalMaxKt, designator)
	default:
		res = base
		res.Rating = RatingGreen
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("XW %d kt RWY %s within limits", comp.CrosswindDisplayKt, designator)
	}

	return applyDirectionUnknownCap(res, wc)
}

func rateCrosswindSteadyUnknown(
	base CheckResult,
	comp ComponentValues,
	redLimit float64,
	personalMaxKt float64,
	designator string,
) CheckResult {
	hasGust := comp.GustCrosswindKt != nil
	gust := 0.0
	if hasGust {
		gust = *comp.GustCrosswindKt
	}

	res := base
	switch {
	case hasGust && gteWithEps(gust, redLimit):
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisAircraft
		res.ExceedsRed = true
		res.Reason = fmt.Sprintf("XW steady unknown, gusts %d kt >= %.1f kt aircraft RED limit on RWY %s",
			*comp.GustCrosswindDisplayKt, redLimit, designator)
	case hasGust && exceedsPersonalUpper(gust, personalMaxKt):
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("XW steady unknown, gusts %d kt >= %.1f kt personal limit on RWY %s",
			*comp.GustCrosswindDisplayKt, personalMaxKt, designator)
	default:
		res.Rating = RatingPurple
		res.SubType = SubTypeIncomplete
		if comp.GustCrosswindDisplayKt != nil {
			res.Reason = fmt.Sprintf("XW steady unknown on RWY %s (gusts %d kt)",
				designator, *comp.GustCrosswindDisplayKt)
		} else {
			res.Reason = fmt.Sprintf("XW steady unknown on RWY %s", designator)
		}
	}
	return res
}

func rateCrosswindNoAircraft(
	base CheckResult,
	comp ComponentValues,
	personalMaxKt float64,
	designator string,
) CheckResult {
	hasGust := comp.GustCrosswindKt != nil
	gust := 0.0
	if hasGust {
		gust = *comp.GustCrosswindKt
	}

	if comp.SteadyUnknown {
		if hasGust && exceedsPersonalUpper(gust, personalMaxKt) {
			base.Rating = RatingPurple
			base.SubType = SubTypeJudgement
			base.Basis = BasisPersonal
			base.Reason = fmt.Sprintf("XW steady unknown, gusts %d kt >= %.1f kt personal limit on RWY %s",
				*comp.GustCrosswindDisplayKt, personalMaxKt, designator)
			return base
		}
		base.Rating = RatingPurple
		base.SubType = SubTypeIncomplete
		base.Reason = fmt.Sprintf("XW steady unknown on RWY %s; aircraft crosswind limit not provided", designator)
		return base
	}

	steady := comp.SteadyCrosswindKt
	switch {
	case exceedsPersonalUpper(steady, personalMaxKt):
		base.Rating = RatingAmber
		base.Basis = BasisPersonal
		base.Reason = fmt.Sprintf("XW %d kt RWY %s >= %.1f kt personal limit (no aircraft limit)",
			comp.CrosswindDisplayKt, designator, personalMaxKt)
	case hasGust && exceedsPersonalUpper(gust, personalMaxKt):
		base.Rating = RatingPurple
		base.SubType = SubTypeJudgement
		base.Basis = BasisPersonal
		base.Reason = fmt.Sprintf("XW steady %d kt OK, gusts %d kt >= %.1f kt personal limit on RWY %s",
			comp.CrosswindDisplayKt, *comp.GustCrosswindDisplayKt, personalMaxKt, designator)
	default:
		base.Rating = RatingPurple
		base.SubType = SubTypeIncomplete
		base.Basis = BasisPersonal
		base.Reason = fmt.Sprintf("XW %d kt RWY %s within personal limit; aircraft crosswind limit not provided",
			comp.CrosswindDisplayKt, designator)
	}
	return base
}

func applyUnverifiedAircraftCap(res CheckResult) CheckResult {
	const suffix = " (unverified aircraft profile)"
	switch res.Rating {
	case RatingGreen:
		res.Rating = RatingPurple
		res.SubType = SubTypeIncomplete
		if !strings.HasSuffix(res.Reason, suffix) {
			res.Reason += suffix
		}
	case RatingAmber:
		res.SubType = SubTypeIncomplete
		if !strings.HasSuffix(res.Reason, suffix) {
			res.Reason += suffix
		}
	}
	return res
}

func rateTailwind(
	comp ComponentValues,
	personalMaxKt float64,
	redLimitKt float64,
	designator string,
	wc WindInput,
) CheckResult {
	res := CheckResult{
		ValueKt:         effectiveTailwind(comp),
		StationICAO:     wc.StationICAO,
		StationCategory: wc.StationCategory,
		SourceKind:      wc.SourceKind,
		Period:          wc.Period,
	}

	if comp.SteadyUnknown || wc.SpeedKt == nil {
		return rateTailwindSteadyUnknown(res, comp, personalMaxKt, redLimitKt, designator)
	}

	steady := comp.SteadyTailwindKt
	hasGust := comp.GustTailwindKt != nil
	gust := 0.0
	if hasGust {
		gust = *comp.GustTailwindKt
	}

	switch {
	case gteWithEps(steady, redLimitKt):
		res.Rating = RatingRed
		res.Basis = BasisSafety
		res.Reason = fmt.Sprintf("TW %d kt RWY %s >= %.1f kt safety limit",
			comp.TailwindDisplayKt, designator, redLimitKt)
	case exceedsPersonalUpper(steady, personalMaxKt):
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		if hasGust && gteWithEps(gust, redLimitKt) {
			res.ExceedsRed = true
			res.Reason = fmt.Sprintf(
				"TW steady %d kt >= %.1f kt personal limit, gusts %d kt >= %.1f kt safety RED limit on RWY %s",
				comp.TailwindDisplayKt, personalMaxKt, *comp.GustTailwindDisplayKt, redLimitKt, designator,
			)
		} else {
			res.Reason = fmt.Sprintf("TW %d kt RWY %s >= %.1f kt personal limit",
				comp.TailwindDisplayKt, designator, personalMaxKt)
		}
	case hasGust && gteWithEps(gust, redLimitKt):
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisSafety
		res.ExceedsRed = true
		res.Reason = fmt.Sprintf("TW steady %d kt OK, gusts %d kt >= %.1f kt safety RED limit on RWY %s",
			comp.TailwindDisplayKt, *comp.GustTailwindDisplayKt, redLimitKt, designator)
	case hasGust && exceedsPersonalUpper(gust, personalMaxKt):
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("TW steady %d kt OK, gusts %d kt >= %.1f kt personal limit on RWY %s",
			comp.TailwindDisplayKt, *comp.GustTailwindDisplayKt, personalMaxKt, designator)
	default:
		res.Rating = RatingGreen
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("TW %d kt RWY %s within limits", comp.TailwindDisplayKt, designator)
	}
	return applyDirectionUnknownCap(res, wc)
}

func rateTailwindSteadyUnknown(
	res CheckResult,
	comp ComponentValues,
	personalMaxKt float64,
	redLimitKt float64,
	designator string,
) CheckResult {
	hasGust := comp.GustTailwindKt != nil
	gust := 0.0
	if hasGust {
		gust = *comp.GustTailwindKt
	}

	switch {
	case hasGust && gteWithEps(gust, redLimitKt):
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisSafety
		res.ExceedsRed = true
		res.Reason = fmt.Sprintf("TW steady unknown, gusts %d kt >= %.1f kt safety RED limit on RWY %s",
			*comp.GustTailwindDisplayKt, redLimitKt, designator)
	case hasGust && exceedsPersonalUpper(gust, personalMaxKt):
		res.Rating = RatingPurple
		res.SubType = SubTypeJudgement
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("TW steady unknown, gusts %d kt >= %.1f kt personal limit on RWY %s",
			*comp.GustTailwindDisplayKt, personalMaxKt, designator)
	default:
		res.Rating = RatingPurple
		res.SubType = SubTypeIncomplete
		if comp.GustTailwindDisplayKt != nil {
			res.Reason = fmt.Sprintf("TW steady unknown on RWY %s (gusts %d kt)",
				designator, *comp.GustTailwindDisplayKt)
		} else {
			res.Reason = fmt.Sprintf("TW steady unknown on RWY %s", designator)
		}
	}
	return res
}

func rateSurfaceWind(surfaceWindKt, personalMaxKt, redLimitKt float64, wc WindInput) CheckResult {
	res := CheckResult{
		ValueKt:         surfaceWindKt,
		StationICAO:     wc.StationICAO,
		StationCategory: wc.StationCategory,
		SourceKind:      wc.SourceKind,
		Period:          wc.Period,
	}

	switch {
	case gtWithEps(surfaceWindKt, redLimitKt):
		res.Rating = RatingRed
		res.Basis = BasisSafety
		res.Reason = fmt.Sprintf("Surface wind %.0f kt > %.0f kt safety limit",
			surfaceWindKt, redLimitKt)
	case exceedsPersonalUpper(surfaceWindKt, personalMaxKt):
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("Surface wind %.0f kt >= %.0f kt personal limit",
			surfaceWindKt, personalMaxKt)
	case wc.SpeedKt == nil:
		res.Rating = RatingPurple
		res.SubType = SubTypeIncomplete
		res.Reason = fmt.Sprintf("Surface wind steady unknown (gust %.0f kt)", surfaceWindKt)
	default:
		res.Rating = RatingGreen
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("Surface wind %.0f kt within limits", surfaceWindKt)
	}
	return applyDirectionUnknownCap(res, wc)
}

func rateGustSpread(gustSpreadKt, personalMaxKt, redLimitKt float64, wc WindInput) CheckResult {
	res := CheckResult{
		ValueKt:         gustSpreadKt,
		StationICAO:     wc.StationICAO,
		StationCategory: wc.StationCategory,
		SourceKind:      wc.SourceKind,
		Period:          wc.Period,
	}

	if wc.SpeedKt == nil {
		res.Rating = RatingPurple
		res.SubType = SubTypeIncomplete
		res.Reason = "Gust spread unavailable: steady wind speed missing"
		return res
	}

	switch {
	case gtWithEps(gustSpreadKt, redLimitKt):
		res.Rating = RatingRed
		res.Basis = BasisSafety
		res.Reason = fmt.Sprintf("Gust spread %.0f kt > %.0f kt safety limit",
			gustSpreadKt, redLimitKt)
	case gtWithEps(gustSpreadKt, personalMaxKt):
		res.Rating = RatingAmber
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("Gust spread %.0f kt > %.0f kt personal limit",
			gustSpreadKt, personalMaxKt)
	default:
		res.Rating = RatingGreen
		res.Basis = BasisPersonal
		res.Reason = fmt.Sprintf("Gust spread %.0f kt within limits", gustSpreadKt)
	}
	return applyDirectionUnknownCap(res, wc)
}

func applyDirectionUnknownCap(res CheckResult, wc WindInput) CheckResult {
	if !wc.DirectionUnknown || res.Rating != RatingGreen {
		return res
	}
	res.Rating = RatingPurple
	res.SubType = SubTypeIncomplete
	res.Basis = ""
	res.Reason += "; wind direction unknown"
	return res
}

func exceedsPersonalUpper(val, limit float64) bool {
	if limit <= trigEpsilon {
		return gtWithEps(val, 0)
	}
	return gteWithEps(val, limit)
}

func selectBestRunway(evals []RunwayEvaluation, wc WindInput) (RunwayEvaluation, string) {
	bestRank := rankUnknown + 1
	for _, ev := range evals {
		r := combinedRunwayRank(ev.Crosswind, ev.Tailwind)
		if r < bestRank {
			bestRank = r
		}
	}

	topTier := make([]RunwayEvaluation, 0, len(evals))
	minXW := math.Inf(1)
	minTW := math.Inf(1)
	for _, ev := range evals {
		if combinedRunwayRank(ev.Crosswind, ev.Tailwind) != bestRank {
			continue
		}
		topTier = append(topTier, ev)
		xw := effectiveCrosswind(ev.Components)
		tw := effectiveTailwind(ev.Components)
		if xw < minXW {
			minXW = xw
		}
		if tw < minTW {
			minTW = tw
		}
	}

	tied := make([]RunwayEvaluation, 0, len(topTier))
	for _, ev := range topTier {
		xw := effectiveCrosswind(ev.Components)
		tw := effectiveTailwind(ev.Components)
		if xw <= minXW+RunwayTieToleranceKt+trigEpsilon && tw <= minTW+RunwayTieToleranceKt+trigEpsilon {
			tied = append(tied, ev)
		}
	}
	if len(tied) == 0 {
		tied = fallbackLowestCombinedWind(topTier)
	}

	best := tied[0]
	for _, cand := range tied[1:] {
		if runwayBeats(cand.Runway, best.Runway) {
			best = cand
		}
	}

	return best, formatAssumedReason(best.Runway.Designator, wc, len(tied) > 1)
}

func fallbackLowestCombinedWind(topTier []RunwayEvaluation) []RunwayEvaluation {
	minTotal := math.Inf(1)
	for _, ev := range topTier {
		total := effectiveCrosswind(ev.Components) + effectiveTailwind(ev.Components)
		if total < minTotal {
			minTotal = total
		}
	}
	out := make([]RunwayEvaluation, 0, len(topTier))
	for _, ev := range topTier {
		total := effectiveCrosswind(ev.Components) + effectiveTailwind(ev.Components)
		if total <= minTotal+RunwayTieToleranceKt+trigEpsilon {
			out = append(out, ev)
		}
	}
	return out
}

func effectiveCrosswind(c ComponentValues) float64 {
	if c.GustCrosswindKt != nil && *c.GustCrosswindKt > c.SteadyCrosswindKt {
		return *c.GustCrosswindKt
	}
	return c.SteadyCrosswindKt
}

func effectiveTailwind(c ComponentValues) float64 {
	if c.GustTailwindKt != nil && *c.GustTailwindKt > c.SteadyTailwindKt {
		return *c.GustTailwindKt
	}
	return c.SteadyTailwindKt
}

func combinedRunwayRank(xw, tw CheckResult) int {
	return max(runwaySelectionRank(xw), runwaySelectionRank(tw))
}

func runwaySelectionRank(c CheckResult) int {
	switch c.Rating {
	case RatingGreen:
		return rankGreen
	case RatingPurple:
		if c.SubType == SubTypeIncomplete {
			return rankIncomplete
		}
		if c.ExceedsRed {
			return rankJudgementRed
		}
		return rankJudgement
	case RatingAmber:
		if c.ExceedsRed {
			return rankAmberRed
		}
		return rankAmber
	case RatingRed:
		return rankRed
	default:
		return rankUnknown
	}
}

func runwayBeats(a, b Runway) bool {
	if a.HasDeclaredDistances != b.HasDeclaredDistances {
		return a.HasDeclaredDistances
	}
	aPaved := isPavedSurface(a.Surface)
	bPaved := isPavedSurface(b.Surface)
	if aPaved != bPaved {
		return aPaved
	}
	if a.LengthM != b.LengthM {
		return a.LengthM > b.LengthM
	}
	return a.Designator < b.Designator
}

func isPavedSurface(surface string) bool {
	switch strings.ToLower(strings.TrimSpace(surface)) {
	case "asphalt", "bitumen", "bitumen (composite)", "concrete":
		return true
	default:
		return false
	}
}

func formatAssumedReason(designator string, wc WindInput, usedTieBreaker bool) string {
	hasGust := wc.GustKt != nil && *wc.GustKt > trigEpsilon
	if (wc.IsCalm || (wc.SpeedKt != nil && *wc.SpeedKt <= trigEpsilon)) && !hasGust {
		return fmt.Sprintf("calm wind; assumed RWY %s", designator)
	}
	if wc.IsVariable || wc.DirTrueDeg == nil {
		return fmt.Sprintf("variable wind; assumed RWY %s (worst-case all directions evaluated)", designator)
	}
	if usedTieBreaker {
		return fmt.Sprintf("assumed RWY %s by tie-breaker", designator)
	}
	return fmt.Sprintf("assumed RWY %s (most favorable wind)", designator)
}

// applyWindowModifier caps the rating of a wind which need not occur at the time of the flight at amber. It never
// ranks a stronger wind better than a weaker one, so every rating with a gust beyond red becomes plain amber too.
func applyWindowModifier(res CheckResult, sourceKind string) CheckResult {
	overRed := res.Rating == RatingRed ||
		(res.ExceedsRed && (res.Rating == RatingAmber || res.Rating == RatingPurple))
	judgement := res.Rating == RatingPurple && res.SubType == SubTypeJudgement

	var (
		note   string
		capped bool
	)
	switch sourceKind {
	case SourceTafTempoOuter, SourceMetarTempoOuter:
		note, capped = " (TEMPO outside core window)", overRed
	case SourceTafProb:
		note, capped = " (PROB30/40)", overRed || judgement || res.Rating == RatingAmber
	case SourceTafBecmgTransition, SourceMetarBecmgTransition:
		note, capped = " (BECMG in transition)", overRed || judgement
	}
	if !capped {
		return res
	}
	if res.Rating != RatingAmber {
		res.Rating = RatingAmber
		res.SubType = ""
	}
	res.ExceedsRed = false
	res.Reason += note
	return res
}

func mergeCheckResult(a, b CheckResult) (CheckResult, bool) {
	if a.Rating == RatingUnknown {
		return b, true
	}
	if b.Rating == RatingUnknown {
		return a, false
	}

	pa := mergePrecedence(a)
	pb := mergePrecedence(b)

	var (
		winner CheckResult
		bWon   bool
	)
	if pb > pa || (pb == pa && b.ValueKt > a.ValueKt+trigEpsilon) {
		winner = b
		bWon = true
	} else {
		winner = a
	}

	if winner.Rating == RatingAmber {
		if a.ExceedsRed || b.ExceedsRed {
			winner.ExceedsRed = true
		}
		if a.SubType == SubTypeIncomplete || b.SubType == SubTypeIncomplete {
			winner.SubType = SubTypeIncomplete
		}
	}
	return winner, bWon
}

func mergePrecedence(c CheckResult) int {
	switch c.Rating {
	case RatingGreen:
		return mergeGreen
	case RatingPurple:
		if c.SubType == SubTypeIncomplete {
			return mergeIncomplete
		}
		if c.ExceedsRed {
			return mergeJudgementRed
		}
		return mergeJudgement
	case RatingAmber:
		if c.ExceedsRed {
			return mergeAmberRed
		}
		return mergeAmber
	case RatingRed:
		return mergeRed
	default:
		return mergeUnknown
	}
}

func allDistant(cases []WindInput) bool {
	if len(cases) == 0 {
		return false
	}
	for _, wc := range cases {
		distant := wc.StationCategory == StationCategoryDistantProxy || wc.StationCategory == StationCategoryDistantPin
		if !distant || wc.Covers {
			return false
		}
	}
	return true
}

func distantStationName(cases []WindInput) string {
	if slices.ContainsFunc(cases, func(wc WindInput) bool { return wc.StationCategory == StationCategoryDistantPin }) {
		return "distant pin"
	}
	return "distant proxy"
}

func applyDistantCap(res CheckResult, distantName, aerodromeICAO string) CheckResult {
	if res.Rating != RatingGreen {
		return res
	}
	res.Rating = RatingPurple
	res.SubType = SubTypeIncomplete
	res.Reason = fmt.Sprintf("%s; only %s station available for %s", res.Reason, distantName, aerodromeICAO)
	return res
}

func applyPartialWindGapCap(res CheckResult) CheckResult {
	if res.Rating != RatingGreen {
		return res
	}
	res.Rating = RatingPurple
	res.SubType = SubTypeIncomplete
	res.Reason += "; partial wind station gap"
	return res
}

func minTimePtr(a, b *time.Time) *time.Time {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if b.Before(*a) {
		return b
	}
	return a
}

func unknownEvalResult(reason string, notes []AwarenessNote, notChecked []NotCheckedItem) EvalResult {
	unk := CheckResult{Rating: RatingUnknown, Reason: reason}
	return EvalResult{
		Crosswind:     unk,
		Tailwind:      unk,
		SurfaceWind:   unk,
		GustSpread:    unk,
		Notes:         notes,
		NotChecked:    notChecked,
		AssumedReason: reason,
	}
}
