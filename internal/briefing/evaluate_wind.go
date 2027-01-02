package briefing

import (
	"cmp"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func evaluateWindChecks(
	wctx *aerodromeWeatherContext,
	in EvalInput,
	seedInvalid bool,
	seedCapReason string,
	seedStaleAt *time.Time,
) ([]Finding, []NotCheckedItem, error) {
	icao := wctx.aerodrome.Aerodrome.ICAO
	if !wctx.hasUsableWeather {
		findings, nc := buildOutageWindFindings(
			icao, wctx.aerodrome.Runways, wctx.inputs, in.Aircraft, outageReason(wctx),
		)
		return findings, nc, nil
	}

	acLimits, fixedLimits, personal := windLimits(in)

	wind, err := extractWindInputs(wctx, icao, acLimits, fixedLimits, personal)
	if err != nil {
		return nil, nil, err
	}
	cwRes, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: icao,
		Runways:       wctx.aerodrome.Runways,
		WindCases:     wind.cases,
		Aircraft:      acLimits,
		Fixed:         fixedLimits,
		Personal:      personal,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to evaluate crosswind for %s: %w", icao, err)
	}
	var without map[string]bool
	if wind.neverGreen {
		without = keepWithoutNeverGreen(&cwRes, wind.before)
	}
	endIDs, err := worsenRunwayEnds(&cwRes, wctx, acLimits, fixedLimits, personal)
	if err != nil {
		return nil, nil, err
	}

	missingMetarWindReason := ""
	if wctx.requiresCurrentMetar && !hasCurrentOwnOrRefMetarWind(wctx) {
		missingMetarWindReason = "no current own or reference METAR wind available"
	}

	base := cwRes
	if wind.baseRes != nil {
		base = *wind.baseRes
	}
	xwIDs, xwStale := wind.inputsOf(rules.CheckCrosswind, crosswindOf, cwRes, base, without)
	twIDs, twStale := wind.inputsOf(rules.CheckTailwind, tailwindOf, cwRes, base, without)
	swIDs, swStale := wind.inputsOf(rules.CheckSurfaceWind, surfaceWindOf, cwRes, base, without)
	gsIDs, gsStale := wind.inputsOf(rules.CheckGustSpread, gustSpreadOf, cwRes, base, without)
	xwIDs = dedupUUIDs(append(xwIDs, endIDs...))
	xwStale, twStale = minTimePtr(xwStale, seedStaleAt), minTimePtr(twStale, seedStaleAt)

	after, err := addAfterWindowWind(&cwRes, wctx, acLimits, fixedLimits, personal)
	if err != nil {
		return nil, nil, err
	}

	hasOwnOrRefWind, hasOwnOrRefSteady := windOwnOrRefCoverage(wind.coverage)
	xwFinding := buildCrosswindFinding(
		icao, cwRes, in, wctx, missingMetarWindReason, seedInvalid, seedCapReason, hasOwnOrRefWind, xwStale, xwIDs,
	)
	twFinding := buildTailwindFinding(
		icao, cwRes, in, wctx, missingMetarWindReason, seedInvalid, seedCapReason, hasOwnOrRefWind, twStale, twIDs,
	)
	swFinding := buildSurfaceWindFinding(
		icao, cwRes, in, wctx, missingMetarWindReason, hasOwnOrRefWind, swStale, swIDs,
	)
	gsFinding := buildGustSpreadFinding(
		icao, cwRes, in, wctx, missingMetarWindReason, hasOwnOrRefSteady, gsStale, gsIDs,
	)

	findings := []Finding{xwFinding, twFinding, swFinding, gsFinding}
	applyViaStations(findings, wctx)
	after.addSources(findings, wctx)
	if note := buildEstimatedHeadingNote(icao, cwRes); note != nil {
		findings = append(findings, *note)
	}

	return findings, windNotChecked(cwRes, missingMetarWindReason), nil
}

// windLimits returns the limits of a wind evaluation: of the aircraft, the fixed ones and those of the pilot.
func windLimits(in EvalInput) (*crosswind.AircraftLimits, crosswind.FixedLimits, crosswind.PersonalMinima) {
	var acLimits *crosswind.AircraftLimits
	if in.Aircraft != nil {
		acLimits = &crosswind.AircraftLimits{
			MaxDemonstratedCrosswindKt: in.Aircraft.MaxDemoCrosswindKt,
			Unverified:                 in.Aircraft.TypeUnverified,
		}
	}
	fixedLimits := crosswind.FixedLimits{
		TailwindRedKt:                in.Rules.TailwindSafetyRedKt(),
		SurfaceWindRedKt:             in.Rules.SurfaceWindSafetyRedKt(),
		GustSpreadRedKt:              in.Rules.GustSpreadSafetyRedKt(),
		AircraftCrosswindRedMarginKt: in.Rules.AircraftCrosswindRedMarginKt(),
	}
	personal := crosswind.PersonalMinima{
		CrosswindGreenMaxKt:   float64(in.Minima.Data.CrosswindGreenMaxKt),
		TailwindGreenMaxKt:    float64(in.Minima.Data.TailwindGreenMaxKt),
		SurfaceWindGreenMaxKt: float64(in.Minima.Data.SurfaceWindGreenMaxKt),
		GustSpreadGreenMaxKt:  float64(in.Minima.Data.GustSpreadGreenMaxKt),
	}
	return acLimits, fixedLimits, personal
}

func windNotChecked(cwRes crosswind.EvalResult, missingMetarWindReason string) []NotCheckedItem {
	notChecked := make([]NotCheckedItem, 0, len(cwRes.NotChecked)+1)
	for _, nc := range cwRes.NotChecked {
		notChecked = append(notChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   nc.Item,
			Reason: nc.Reason,
		})
	}
	if missingMetarWindReason != "" {
		notChecked = append(notChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   "current surface wind observation",
			Reason: ReasonMissing,
		})
	}
	return notChecked
}

func buildOutageWindFindings(
	icao string,
	runways []crosswind.Runway,
	inputs []SnapshotInput,
	aircraft *AircraftInput,
	reason string,
) ([]Finding, []NotCheckedItem) {
	ids := collectInputIDsForSubject(inputs, icao)
	codes := []string{
		rules.CheckCrosswind,
		rules.CheckTailwind,
		rules.CheckSurfaceWind,
		rules.CheckGustSpread,
	}
	findings := make([]Finding, 0, len(codes)+1)
	for _, code := range codes {
		c := code
		r := RatingUnknown
		findings = append(findings, Finding{
			ID:        mustUUIDv7(),
			Kind:      KindCheck,
			CheckCode: &c,
			Subject:   icao,
			Rating:    &r,
			Reason:    reason,
			Values:    map[string]any{"station_status": InputStatusMissing},
			InputIDs:  ids,
		})
	}
	for _, rwy := range runways {
		if rwy.Status == crosswind.RunwayStatusOpen &&
			rwy.Usage == crosswind.RunwayUsageNormal &&
			rwy.HeadingSource == crosswind.HeadingSourceEstimated &&
			rwy.TrueHeading != nil {
			findings = append(findings, makeEstimatedHeadingNoteFinding(icao, rwy.Designator, *rwy.TrueHeading))
			break
		}
	}

	var notChecked []NotCheckedItem
	if aircraft == nil {
		notChecked = append(notChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   "aircraft crosswind limit",
			Reason: ReasonNotProvided,
		})
	} else if aircraft.TypeUnverified {
		notChecked = append(notChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   "aircraft crosswind limit (unverified profile)",
			Reason: ReasonMissing,
		})
	}
	return findings, notChecked
}

// windInputs are the wind of the reports of an aerodrome which the wind checks rate.
type windInputs struct {
	cases []crosswind.WindInput
	ids   []uuid.UUID
	// coverage are the cases without those of stations which never give green
	coverage []crosswind.WindInput
	// neverGreen is set when a case of such a station is among cases, before rates the others, or is nil
	neverGreen bool
	before     *crosswind.EvalResult
	beforeIDs  []uuid.UUID
	// baseRes rates them without the METARs which only escalate, or is nil when there is no such METAR or nothing else
	baseRes     *crosswind.EvalResult
	baseStaleAt *time.Time
}

// inputsOf gives the inputs and the staleness of a check of res, without the METARs which only worsen when they do
// not make it worse.
func (w windInputs) inputsOf(
	code string,
	check func(crosswind.EvalResult) crosswind.CheckResult,
	res, base crosswind.EvalResult,
	without map[string]bool,
) ([]uuid.UUID, *time.Time) {
	ids, withStaleAt := w.ids, res.StaleAt
	if without[code] {
		ids, withStaleAt = w.beforeIDs, nil
		if w.before != nil {
			withStaleAt = w.before.StaleAt
		}
	}
	stale := windStaleAt(check(res), check(base), withStaleAt, base.StaleAt, w.baseStaleAt)
	return dedupUUIDs(ids), stale
}

// windStaleAt is the stale_at of one wind check. An escalating METAR which does not make the check worse must not
// end its green early, so the check then keeps the end which it has without that METAR.
func windStaleAt(
	with, without crosswind.CheckResult,
	withStaleAt, withoutStaleAt, baseStaleAt *time.Time,
) *time.Time {
	if metarWorsensWind(with, without) {
		return windCheckStaleAt(with, withStaleAt, baseStaleAt)
	}
	return windCheckStaleAt(without, withoutStaleAt, baseStaleAt)
}

func metarWorsensWind(with, without crosswind.CheckResult) bool {
	if without.Rating == RatingUnknown {
		return true
	}
	if !isEscalatingWindCheck(with) {
		return false
	}
	rank, base := windCheckSeverityRank(with), windCheckSeverityRank(without)
	if rank != base {
		return rank > base
	}
	// an amber check keeps its rank when a METAR leaves it incomplete
	incomplete := with.SubType == SubTypeIncomplete && without.SubType != SubTypeIncomplete
	return with.ValueKt > without.ValueKt || (with.ValueKt == without.ValueKt && incomplete)
}

func extractWindInputs(
	wctx *aerodromeWeatherContext,
	icao string,
	acLimits *crosswind.AircraftLimits,
	fixedLimits crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) (windInputs, error) {
	out := windInputs{cases: make([]crosswind.WindInput, 0), ids: make([]uuid.UUID, 0)}
	escMetars, neverGreen := collectWindCases(wctx, &out)
	evaluate := func(res **crosswind.EvalResult) error {
		if len(out.cases) == 0 {
			return nil
		}
		r, err := crosswind.Evaluate(crosswind.EvalInput{
			AerodromeICAO: icao,
			Runways:       wctx.aerodrome.Runways,
			WindCases:     out.cases,
			Aircraft:      acLimits,
			Fixed:         fixedLimits,
			Personal:      personal,
		})
		if err != nil {
			return fmt.Errorf("failed to evaluate base wind for %q: %w", icao, err)
		}
		*res = &r
		return nil
	}

	var err error
	if len(escMetars) > 0 {
		if err = evaluate(&out.baseRes); err != nil {
			return windInputs{}, err
		}
		for _, pm := range escMetars {
			if _, err = appendWorseWinds(&out, wctx, pm, out.baseRes, acLimits, fixedLimits, personal); err != nil {
				return windInputs{}, err
			}
		}
	}
	out.coverage = out.cases
	if len(neverGreen) == 0 {
		return out, nil
	}

	if err = evaluate(&out.before); err != nil {
		return windInputs{}, err
	}
	out.beforeIDs = slices.Clone(out.ids)
	for _, pm := range neverGreen {
		if err = appendNeverGreenWinds(&out, wctx, pm, acLimits, fixedLimits, personal); err != nil {
			return windInputs{}, err
		}
	}
	return out, nil
}

// collectWindCases adds the winds which rate in full to out and returns the METARs which only make a check worse,
// apart from them those of stations which never give green.
func collectWindCases(wctx *aerodromeWeatherContext, out *windInputs) ([]preparedMetar, []preparedMetar) {
	var escMetars, neverGreen []preparedMetar
	for _, pm := range wctx.ratedMetars {
		// the wind of a METAR may do the same for all four checks
		use := metarUse(wctx, pm, rules.CheckSurfaceWind)
		switch {
		case use == metarNote:
		case onlyWorsens(pm, use):
			neverGreen = append(neverGreen, pm)
		case use != metarRates:
			escMetars = append(escMetars, pm)
		default:
			stale := pm.staleAt
			wcs := metarToCrosswindInputs(pm, wctx.aerodrome, &stale)
			out.cases = append(out.cases, wcs...)
			out.ids = append(out.ids, pm.inputID)
			for _, wc := range wcs {
				if wc.SpeedKt != nil || wc.GustKt != nil {
					out.baseStaleAt = minTimePtr(out.baseStaleAt, &stale)
					break
				}
			}
		}
	}

	for _, pt := range wctx.overlappingTafs {
		tafCases := extractTafWindInputs(pt, wctx.aerodrome)
		// the wind checks have no hazard which another TAF still rates beside a complete own one
		if len(tafCases) > 0 && tafCounts(wctx, pt, rules.CheckSurfaceWind, "") {
			stale := pt.staleAt
			out.ids = append(out.ids, pt.inputID)
			out.cases = append(out.cases, tafCases...)
			out.baseStaleAt = minTimePtr(out.baseStaleAt, &stale)
		}
	}
	return escMetars, neverGreen
}

// onlyWorsens reports whether the wind of a METAR gives green to no check and leaves an unknown one unknown, as also
// an automatically chosen distant station does from 2 h ahead.
func onlyWorsens(pm preparedMetar, use metarUsage) bool {
	return isNeverGreen(pm.selected) || use == metarWorsens ||
		(pm.selected.Category == weather.StationCategoryDistantProxy && use != metarRates)
}

// appendWorseWinds adds the winds of a METAR where they make a check worse than base, and reports whether it did.
func appendWorseWinds(
	out *windInputs,
	wctx *aerodromeWeatherContext,
	pm preparedMetar,
	base *crosswind.EvalResult,
	acLimits *crosswind.AircraftLimits,
	fixedLimits crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) (bool, error) {
	stale := pm.staleAt
	use := metarUse(wctx, pm, rules.CheckSurfaceWind)
	hazardsOnly := use == metarWorsensHazards || use == metarWorsensRated
	added := false
	for _, wc := range metarToCrosswindInputs(pm, wctx.aerodrome, &stale) {
		applies, err := escalationWindApplies(
			wctx.aerodrome.Aerodrome.ICAO, wctx.aerodrome.Runways, wc, hazardsOnly,
			acLimits, fixedLimits, personal, base,
		)
		if err != nil {
			return false, err
		}
		if applies {
			out.cases = append(out.cases, wc)
			added = true
		}
	}
	if added {
		out.ids = append(out.ids, pm.inputID)
	}
	return added, nil
}

// appendNeverGreenWinds adds the winds of a METAR which never gives green, where they make a check worse than the
// other reports do.
func appendNeverGreenWinds(
	out *windInputs,
	wctx *aerodromeWeatherContext,
	pm preparedMetar,
	acLimits *crosswind.AircraftLimits,
	fixedLimits crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) error {
	added, err := appendWorseWinds(out, wctx, pm, out.before, acLimits, fixedLimits, personal)
	if added {
		out.neverGreen = true
		if out.baseRes == nil {
			// without another report no check keeps an end of its own
			out.baseRes = out.before
		}
	}
	return err
}

// worsenRunwayEnds shows on each runway end the wind of every METAR which counts for the rating, also of one which
// makes no check worse. The TAFs are all rated, and the METAR of a station which is only a note stays out. It returns
// the inputs of the METARs which worsen an end.
func worsenRunwayEnds(
	res *crosswind.EvalResult,
	wctx *aerodromeWeatherContext,
	aircraft *crosswind.AircraftLimits,
	fixed crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) ([]uuid.UUID, error) {
	ids, err := endsOfNeverGreen(res, wctx, aircraft, fixed, personal)
	if err != nil {
		return nil, err
	}
	rated := slices.Clone(res.RunwayEvaluations)
	for _, pm := range wctx.ratedMetars {
		if metarUse(wctx, pm, rules.CheckSurfaceWind) == metarNote {
			continue
		}
		stale := pm.staleAt
		in := crosswind.EvalInput{
			AerodromeICAO: wctx.aerodrome.Aerodrome.ICAO,
			Runways:       wctx.aerodrome.Runways,
			WindCases:     metarToCrosswindInputs(pm, wctx.aerodrome, &stale),
			Aircraft:      aircraft,
			Fixed:         fixed,
			Personal:      personal,
		}
		// against the rated ends alone, so that the order of the reports does not matter
		probe := crosswind.EvalResult{RunwayEvaluations: rated}
		failed := crosswind.WorsenRunwayEnds(&probe, in)
		if failed == nil {
			failed = crosswind.WorsenRunwayEnds(res, in)
		}
		if failed != nil {
			return nil, fmt.Errorf("failed to evaluate the runway ends for %q: %w", in.AerodromeICAO, failed)
		}
		if !reflect.DeepEqual(shownEnds(probe.RunwayEvaluations), shownEnds(rated)) {
			ids = append(ids, pm.inputID)
		}
	}
	return ids, nil
}

// endsOfNeverGreen gives a crosswind check without any runway end, as no other report has a readable wind, the ends
// of the METARs which only worsen, without a green one, and their wind with the runway it favors. The check stays
// unknown. Ends which are no worse than incomplete say nothing and stay out. It returns the inputs of these METARs.
func endsOfNeverGreen(
	res *crosswind.EvalResult,
	wctx *aerodromeWeatherContext,
	aircraft *crosswind.AircraftLimits,
	fixed crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
) ([]uuid.UUID, error) {
	if len(res.RunwayEvaluations) > 0 {
		return nil, nil
	}
	var cases []crosswind.WindInput
	var ids []uuid.UUID
	for _, pm := range wctx.ratedMetars {
		if use := metarUse(wctx, pm, rules.CheckSurfaceWind); use == metarNote || !onlyWorsens(pm, use) {
			continue
		}
		stale := pm.staleAt
		cases = append(cases, metarToCrosswindInputs(pm, wctx.aerodrome, &stale)...)
		ids = append(ids, pm.inputID)
	}
	if len(cases) == 0 {
		return nil, nil
	}
	further, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: wctx.aerodrome.Aerodrome.ICAO,
		Runways:       wctx.aerodrome.Runways,
		WindCases:     cases,
		Aircraft:      aircraft,
		Fixed:         fixed,
		Personal:      personal,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate the runway ends for %q: %w", wctx.aerodrome.Aerodrome.ICAO, err)
	}
	worse := slices.ContainsFunc(further.RunwayEvaluations, func(ev crosswind.RunwayEvaluation) bool {
		return isEscalatingWindCheck(ev.Crosswind) && !isIncomplete(ev.Crosswind.Rating, ev.Crosswind.SubType)
	})
	if !worse {
		return nil, nil
	}
	res.Components, res.GoverningWind = further.Components, further.GoverningWind
	res.ChosenDesignator, res.AssumedReason = further.ChosenDesignator, further.AssumedReason
	res.HeadingTrueDeg, res.HeadingSource = further.HeadingTrueDeg, further.HeadingSource
	res.RunwayEvaluations = further.RunwayEvaluations
	capUnratedRunwayEnds(res.RunwayEvaluations)
	return ids, nil
}

// shownEnds is what the runway ends show of the winds which count against a runway. A lower headwind alone does not
// count: a calm report would else be an input of the check.
func shownEnds(evals []crosswind.RunwayEvaluation) []map[string]any {
	ends := buildRunwayEndsPayload(evals)
	for _, end := range ends {
		delete(end, "steady_headwind_kt")
		delete(end, "steady_headwind_display_kt")
	}
	return ends
}

// capUnratedRunwayEnds takes green from the ends which only a station which never gives green rates.
func capUnratedRunwayEnds(evals []crosswind.RunwayEvaluation) {
	for i := range evals {
		if evals[i].Crosswind.Rating == RatingGreen {
			evals[i].Crosswind.Rating, evals[i].Crosswind.SubType = RatingPurple, SubTypeIncomplete
		}
	}
}

func crosswindOf(r crosswind.EvalResult) crosswind.CheckResult   { return r.Crosswind }
func tailwindOf(r crosswind.EvalResult) crosswind.CheckResult    { return r.Tailwind }
func surfaceWindOf(r crosswind.EvalResult) crosswind.CheckResult { return r.SurfaceWind }
func gustSpreadOf(r crosswind.EvalResult) crosswind.CheckResult  { return r.GustSpread }

// keepWithoutNeverGreen gives every check which the stations which never give green do not make worse the result
// without them, with what governs it, and returns these checks. A check which no other report rates stays unknown
// unless such a station makes it more than incomplete: a cap alone says nothing about the wind.
func keepWithoutNeverGreen(res, before *crosswind.EvalResult) map[string]bool {
	unknown := crosswind.CheckResult{Rating: RatingUnknown, Reason: "wind unavailable; check manually"}
	base := crosswind.EvalResult{Crosswind: unknown, Tailwind: unknown, SurfaceWind: unknown, GustSpread: unknown}
	if before != nil {
		base = *before
	}
	kept := map[string]bool{}
	keep := func(code string, check func(crosswind.EvalResult) crosswind.CheckResult) bool {
		cur := check(*res)
		kept[code] = !isEscalatingWindCheck(cur) || !metarWorsensWind(cur, check(base)) ||
			check(base).Rating == RatingUnknown && isIncomplete(cur.Rating, cur.SubType)
		return kept[code]
	}
	if keep(rules.CheckCrosswind, crosswindOf) {
		res.Crosswind, res.Components, res.GoverningWind = base.Crosswind, base.Components, base.GoverningWind
		res.ChosenDesignator, res.AssumedReason = base.ChosenDesignator, base.AssumedReason
		res.HeadingTrueDeg, res.HeadingSource = base.HeadingTrueDeg, base.HeadingSource
		res.RunwayEvaluations = slices.Clone(base.RunwayEvaluations)
	} else if base.Crosswind.Rating == RatingUnknown {
		capUnratedRunwayEnds(res.RunwayEvaluations)
	}
	if keep(rules.CheckTailwind, tailwindOf) {
		res.Tailwind = base.Tailwind
		res.GoverningTailwindDesignator = base.GoverningTailwindDesignator
		res.GoverningTailwindComponents = base.GoverningTailwindComponents
	}
	if keep(rules.CheckSurfaceWind, surfaceWindOf) {
		res.SurfaceWind, res.GoverningSurfaceWindKt = base.SurfaceWind, base.GoverningSurfaceWindKt
	}
	if keep(rules.CheckGustSpread, gustSpreadOf) {
		res.GustSpread, res.GoverningGustSpreadKt = base.GustSpread, base.GoverningGustSpreadKt
	}
	return kept
}

func metarToCrosswindInputs(
	pm preparedMetar,
	ad AerodromeEvalInput,
	staleAt *time.Time,
) []crosswind.WindInput {
	if pm.metar == nil {
		return []crosswind.WindInput{{
			StationICAO:     pm.selected.Station.ICAO,
			StationCategory: pm.selected.Category,
			SourceKind:      crosswind.SourceMetar,
			StaleAt:         staleAt,
		}}
	}

	trendWinds := weather.OverlappingMetarTrendWinds(
		pm.metar,
		ad.WindowStart.UTC(),
		ad.WindowEnd.UTC(),
		ad.CoreStart.UTC(),
		ad.CoreEnd.UTC(),
	)

	out := make([]crosswind.WindInput, 0, 1+len(trendWinds))
	out = append(out, packGroupWindInput(
		pm.metar.Elements.Wind,
		pm.selected.Station.ICAO,
		pm.selected.Category,
		crosswind.SourceMetar,
		pm.metar.IssuedAtUTC,
		staleAt,
	))

	for i := range trendWinds {
		tw := &trendWinds[i]
		srcKind := mapMetarTrendWindSourceKind(*tw)
		out = append(out, packGroupWindInput(
			&tw.Wind,
			pm.selected.Station.ICAO,
			pm.selected.Category,
			srcKind,
			pm.metar.IssuedAtUTC,
			staleAt,
		))
	}
	return out
}

func mapMetarTrendWindSourceKind(tw weather.MetarTrendWind) string {
	if tw.InTransition {
		return crosswind.SourceMetarBecmgTransition
	}
	if tw.TrendKind == weather.GroupKindTEMPO && !tw.InCore {
		return crosswind.SourceMetarTempoOuter
	}
	return crosswind.SourceMetar
}

func escalationWindApplies(
	icao string,
	runways []crosswind.Runway,
	wc crosswind.WindInput,
	hazardsOnly bool,
	acLimits *crosswind.AircraftLimits,
	fixedLimits crosswind.FixedLimits,
	personal crosswind.PersonalMinima,
	baseRes *crosswind.EvalResult,
) (bool, error) {
	if !hasReadingSpeed(wc) && (!hazardsOnly || !hasReadingGust(wc)) {
		return !hazardsOnly, nil
	}
	// alone, a distant station would get the cap for distant ones and rank worse than a green check of the others
	wc.Covers = true
	escRes, err := crosswind.Evaluate(crosswind.EvalInput{
		AerodromeICAO: icao,
		Runways:       runways,
		WindCases:     []crosswind.WindInput{wc},
		Aircraft:      acLimits,
		Fixed:         fixedLimits,
		Personal:      personal,
	})
	if err != nil {
		return false, fmt.Errorf("failed to evaluate escalation wind for %s: %w", icao, err)
	}
	worse := func(esc, base crosswind.CheckResult) bool {
		if hazardsOnly && isIncomplete(esc.Rating, esc.SubType) {
			return false
		}
		if baseRes == nil {
			return isEscalatingWindCheck(esc)
		}
		// also a stronger wind of the same rating is to be shown
		return isEscalatingWindCheck(esc) && metarWorsensWind(esc, base)
	}
	base := crosswind.EvalResult{}
	if baseRes != nil {
		base = *baseRes
	}
	return worse(escRes.Crosswind, base.Crosswind) || worse(escRes.Tailwind, base.Tailwind) ||
		worse(escRes.SurfaceWind, base.SurfaceWind) || worse(escRes.GustSpread, base.GustSpread), nil
}

func isEscalatingWindCheck(c crosswind.CheckResult) bool {
	return c.Rating == RatingRed || c.Rating == RatingAmber || c.Rating == RatingPurple
}

func windCheckSeverityRank(c crosswind.CheckResult) int {
	switch c.Rating {
	case RatingRed:
		return windRankRed
	case RatingAmber:
		if c.ExceedsRed {
			return windRankAmberRed
		}
		return windRankAmber
	case RatingPurple:
		if c.SubType == SubTypeJudgement {
			if c.ExceedsRed {
				return windRankJudgementRed
			}
			return windRankJudgement
		}
		return windRankIncomplete
	case RatingGreen:
		return windRankGreen
	default:
		return windRankUnknown
	}
}

func windOwnOrRefCoverage(cases []crosswind.WindInput) (bool, bool) {
	hasWind := false
	hasSteady := false
	for _, wc := range cases {
		if !isOwnOrRefCategory(wc.StationCategory) && !wc.Covers {
			continue
		}
		if hasReadingSpeed(wc) {
			hasWind = true
			hasSteady = true
		} else if hasReadingGust(wc) {
			hasWind = true
		}
		for _, cr := range wc.ConflictingReadings {
			if hasReadingSpeed(cr) {
				hasWind = true
				hasSteady = true
			} else if hasReadingGust(cr) {
				hasWind = true
			}
		}
	}
	return hasWind, hasSteady
}

func hasReadingSpeed(wc crosswind.WindInput) bool {
	return wc.SpeedKt != nil && !math.IsNaN(*wc.SpeedKt) && *wc.SpeedKt >= 0
}

func hasReadingGust(wc crosswind.WindInput) bool {
	return wc.GustKt != nil && !math.IsNaN(*wc.GustKt) && *wc.GustKt >= 0
}

func hasCurrentOwnOrRefMetarWind(wctx *aerodromeWeatherContext) bool {
	for _, pm := range wctx.ratedMetars {
		if !isOwnOrRefCategory(pm.selected.Category) || isTafStation(pm.selected) {
			continue
		}
		if pm.metar == nil {
			continue
		}
		for _, w := range pm.metar.Elements.AllWinds() {
			if w.SpeedKt != nil && !math.IsNaN(*w.SpeedKt) && *w.SpeedKt >= 0 {
				return true
			}
		}
	}
	return false
}

func windCheckStaleAt(check crosswind.CheckResult, mergedStaleAt, baseStaleAt *time.Time) *time.Time {
	if check.Rating == RatingGreen && check.SourceKind != crosswind.SourceMetar && baseStaleAt != nil {
		return baseStaleAt
	}
	return mergedStaleAt
}

func extractTafWindInputs(pt preparedTaf, ad AerodromeEvalInput) []crosswind.WindInput {
	out := make([]crosswind.WindInput, 0, len(pt.eval.PrevailingSegments))
	stale := pt.staleAt
	stICAO := pt.selected.Station.ICAO
	stCat := pt.selected.Category

	for idx, seg := range pt.eval.PrevailingSegments {
		first := len(out)
		if seg.Kind == weather.GroupKindBECMGTransition && seg.Before != nil {
			out = append(out, tafWindInputs(
				seg.Before.Wind, stICAO, stCat, crosswind.SourceTafPrevailing, pt.taf.IssuedAtUTC, &stale,
			)...)
			if srcKind, ok := tafBecmgTransitionAfterSource(pt, idx, seg, ad); ok {
				out = append(out, tafWindInputs(
					seg.Elements.Wind, stICAO, stCat, srcKind, pt.taf.IssuedAtUTC, &stale,
				)...)
			}
			setPeriod(out[first:], seg.Period())
			continue
		}
		out = append(out, tafWindInputs(
			seg.Elements.Wind, stICAO, stCat, crosswind.SourceTafPrevailing, pt.taf.IssuedAtUTC, &stale,
		)...)
		setPeriod(out[first:], seg.Period())
	}

	for _, g := range pt.eval.OverlappingChangeGroups {
		if !g.HasWind || g.Elements.Wind == nil {
			continue
		}
		srcKind := mapTafOverlaySourceKind(g, ad.CoreStart.UTC(), ad.CoreEnd.UTC())
		first := len(out)
		out = append(out, tafWindInputs(g.Elements.Wind, stICAO, stCat, srcKind, pt.taf.IssuedAtUTC, &stale)...)
		setPeriod(out[first:], g.Period())
	}
	for i := range out {
		out[i].Covers = pt.distantCovers
	}
	return out
}

// tafBecmgTransitionAfterSource returns how the wind after a BECMG change counts during its transition, and false
// when the segment after the change already supplies it. The checks of the weather package use the same rule.
func tafBecmgTransitionAfterSource(
	pt preparedTaf,
	idx int,
	seg weather.TafSegment,
	ad AerodromeEvalInput,
) (string, bool) {
	if seg.OutOfValidity {
		return crosswind.SourceTafPrevailing, true
	}
	if !seg.SettledOverlapsCore {
		return crosswind.SourceTafBecmgTransition, true
	}
	if idx+1 < len(pt.eval.PrevailingSegments) {
		next := pt.eval.PrevailingSegments[idx+1]
		if next.Kind == weather.GroupKindBECMG &&
			weather.IntervalsOverlap(next.StartUTC, next.EndUTC, ad.CoreStart.UTC(), ad.CoreEnd.UTC()) {
			return "", false
		}
	}
	return crosswind.SourceTafPrevailing, true
}

// setPeriod names the TAF group of winds, also of their conflicting readings.
func setPeriod(winds []crosswind.WindInput, period string) {
	for i := range winds {
		winds[i].Period = period
		setPeriod(winds[i].ConflictingReadings, period)
	}
}

func tafWindInputs(
	w *weather.Wind,
	stationICAO string,
	stationCategory string,
	sourceKind string,
	issuedAt time.Time,
	staleAt *time.Time,
) []crosswind.WindInput {
	return []crosswind.WindInput{
		packGroupWindInput(w, stationICAO, stationCategory, sourceKind, issuedAt, staleAt),
	}
}

func packGroupWindInput(
	w *weather.Wind,
	stationICAO string,
	stationCategory string,
	sourceKind string,
	issuedAt time.Time,
	staleAt *time.Time,
) crosswind.WindInput {
	if w == nil {
		return crosswind.WindInput{
			StationICAO:     stationICAO,
			StationCategory: stationCategory,
			SourceKind:      sourceKind,
			IssuedAt:        issuedAt.UTC(),
			StaleAt:         staleAt,
		}
	}
	readings := w.CompositeReadings()
	if len(readings) == 0 {
		return crosswind.WindInput{
			StationICAO:     stationICAO,
			StationCategory: stationCategory,
			SourceKind:      sourceKind,
			IssuedAt:        issuedAt.UTC(),
			StaleAt:         staleAt,
		}
	}
	primary := toCrosswindInput(&readings[0], stationICAO, stationCategory, sourceKind, issuedAt, staleAt)
	if len(readings) > 1 {
		primary.ConflictingReadings = make([]crosswind.WindInput, 0, len(readings)-1)
		for i := 1; i < len(readings); i++ {
			primary.ConflictingReadings = append(primary.ConflictingReadings, toCrosswindInput(
				&readings[i], stationICAO, stationCategory, sourceKind, issuedAt, staleAt,
			))
		}
	}
	return primary
}

func mapTafOverlaySourceKind(g weather.TafGroup, coreStart, coreEnd time.Time) string {
	switch g.Kind {
	case weather.GroupKindPROB30, weather.GroupKindPROB40,
		weather.GroupKindPROB30TEMPO, weather.GroupKindPROB40TEMPO:
		return crosswind.SourceTafProb
	default:
		inCore := weather.IntervalsOverlap(g.ValidFromUTC.UTC(), g.ValidToUTC.UTC(), coreStart, coreEnd)
		if g.OutOfValidity {
			inCore = weather.IntervalsOverlapOutOfValidity(g.ValidFromUTC.UTC(), g.ValidToUTC.UTC(), coreStart, coreEnd)
		}
		if inCore {
			return crosswind.SourceTafTempoCore
		}
		return crosswind.SourceTafTempoOuter
	}
}

func toCrosswindInput(
	w *weather.Wind,
	stationICAO string,
	stationCategory string,
	sourceKind string,
	issuedAt time.Time,
	staleAt *time.Time,
) crosswind.WindInput {
	out := crosswind.WindInput{
		StationICAO:      stationICAO,
		StationCategory:  stationCategory,
		SourceKind:       sourceKind,
		IssuedAt:         issuedAt.UTC(),
		StaleAt:          staleAt,
		IsCalm:           w.IsCalm,
		IsVariable:       w.IsVariable || w.DirectionUnknown,
		DirectionUnknown: w.DirectionUnknown,
		SpeedKt:          w.SpeedKt,
		GustKt:           w.GustKt,
	}
	if w.DirectionDeg != nil {
		d := float64(*w.DirectionDeg)
		out.DirTrueDeg = &d
	}
	if w.VarFromDeg != nil {
		d := float64(*w.VarFromDeg)
		out.VarFromDeg = &d
	}
	if w.VarToDeg != nil {
		d := float64(*w.VarToDeg)
		out.VarToDeg = &d
	}
	if len(w.ExtraVarRanges) > 0 {
		out.ExtraVarRanges = make([][2]float64, len(w.ExtraVarRanges))
		for i, rng := range w.ExtraVarRanges {
			out.ExtraVarRanges[i] = [2]float64{float64(rng[0]), float64(rng[1])}
		}
	}
	return out
}

func buildCrosswindFinding(
	icao string,
	res crosswind.EvalResult,
	in EvalInput,
	wctx *aerodromeWeatherContext,
	windGapReason string,
	seedInvalid bool,
	seedCapReason string,
	hasOwnOrRefSource bool,
	staleAt *time.Time,
	inputIDs []uuid.UUID,
) Finding {
	check := res.Crosswind
	rating, subType, reason := finalizeWindCheck(
		check,
		wctx,
		windGapReason,
		seedInvalid,
		seedCapReason,
		hasOwnOrRefSource,
		icao,
	)

	vals := buildCrosswindValuesMap(res, in)
	if rating == RatingPurple && subType != nil && *subType == SubTypeIncomplete {
		capRunwayEndsGreenToPurple(vals)
	}
	code := rules.CheckCrosswind
	var basis *string
	if check.Basis != "" {
		b := check.Basis
		basis = &b
	}
	return Finding{
		ID:         mustUUIDv7(),
		Kind:       KindCheck,
		CheckCode:  &code,
		Subject:    icao,
		Rating:     &rating,
		SubType:    subType,
		Basis:      basis,
		ExceedsRed: check.ExceedsRed,
		Reason:     reason,
		Values:     vals,
		StaleAt:    staleAt,
		InputIDs:   inputIDs,
	}
}

func buildTailwindFinding(
	icao string,
	res crosswind.EvalResult,
	in EvalInput,
	wctx *aerodromeWeatherContext,
	windGapReason string,
	seedInvalid bool,
	seedCapReason string,
	hasOwnOrRefSource bool,
	staleAt *time.Time,
	inputIDs []uuid.UUID,
) Finding {
	check := res.Tailwind
	rating, subType, reason := finalizeWindCheck(
		check,
		wctx,
		windGapReason,
		seedInvalid,
		seedCapReason,
		hasOwnOrRefSource,
		icao,
	)

	twDesig := res.GoverningTailwindDesignator
	twComp := res.GoverningTailwindComponents
	if twDesig == "" {
		twDesig = res.ChosenDesignator
		twComp = res.Components
	}
	twHeading, twSource := lookupRunwayHeading(wctx.aerodrome.Runways, twDesig, res.HeadingTrueDeg, res.HeadingSource)

	vals := map[string]any{
		valKeyChosenDesignator: twDesig,
		valKeyHeadingTrueDeg:   twHeading,
		valKeyHeadingSource:    twSource,
		valKeySteadyTailwind:   twComp.SteadyTailwindKt,
		valKeySteadyTWDisplay:  twComp.TailwindDisplayKt,
		valKeyPersonalLimitKt:  float64(in.Minima.Data.TailwindGreenMaxKt),
		valKeyRedLimitKt:       in.Rules.TailwindSafetyRedKt(),
		valKeyStationICAO:      check.StationICAO,
		valKeyStationCategory:  check.StationCategory,
	}
	if twComp.GustTailwindKt != nil {
		vals["gust_tailwind_kt"] = *twComp.GustTailwindKt
	}
	if twComp.GustTailwindDisplayKt != nil {
		vals["gust_tailwind_display_kt"] = *twComp.GustTailwindDisplayKt
	}

	code := rules.CheckTailwind
	var basis *string
	if check.Basis != "" {
		b := check.Basis
		basis = &b
	}
	return Finding{
		ID:         mustUUIDv7(),
		Kind:       KindCheck,
		CheckCode:  &code,
		Subject:    icao,
		Rating:     &rating,
		SubType:    subType,
		Basis:      basis,
		ExceedsRed: check.ExceedsRed,
		Reason:     reason,
		Values:     vals,
		StaleAt:    staleAt,
		InputIDs:   inputIDs,
	}
}

func lookupRunwayHeading(
	runways []crosswind.Runway,
	designator string,
	fallbackDeg float64,
	fallbackSource string,
) (float64, string) {
	for _, r := range runways {
		if r.Designator == designator && r.TrueHeading != nil {
			return *r.TrueHeading, r.HeadingSource
		}
	}
	return fallbackDeg, fallbackSource
}

func buildScalarWindFinding(
	icao string,
	checkCode string,
	check crosswind.CheckResult,
	rawValue float64,
	personalLimitKt float64,
	redLimitKt float64,
	wctx *aerodromeWeatherContext,
	windGapReason string,
	hasOwnOrRefSource bool,
	staleAt *time.Time,
	inputIDs []uuid.UUID,
) Finding {
	rating, subType, reason := finalizeWindCheck(check, wctx, windGapReason, false, "", hasOwnOrRefSource, icao)

	vals := map[string]any{
		valKeyRawValue:        rawValue,
		valKeyDisplayValue:    fmt.Sprintf("%.0f", rawValue),
		valKeyUnit:            rules.UnitKnots,
		valKeyPersonalLimitKt: personalLimitKt,
		valKeyRedLimitKt:      redLimitKt,
		valKeyStationICAO:     check.StationICAO,
		valKeyStationCategory: check.StationCategory,
	}

	code := checkCode
	var basis *string
	if check.Basis != "" {
		b := check.Basis
		basis = &b
	}
	return Finding{
		ID:        mustUUIDv7(),
		Kind:      KindCheck,
		CheckCode: &code,
		Subject:   icao,
		Rating:    &rating,
		SubType:   subType,
		Basis:     basis,
		Reason:    reason,
		Values:    vals,
		StaleAt:   staleAt,
		InputIDs:  inputIDs,
	}
}

func buildSurfaceWindFinding(
	icao string,
	res crosswind.EvalResult,
	in EvalInput,
	wctx *aerodromeWeatherContext,
	windGapReason string,
	hasOwnOrRefSource bool,
	staleAt *time.Time,
	inputIDs []uuid.UUID,
) Finding {
	return buildScalarWindFinding(
		icao,
		rules.CheckSurfaceWind,
		res.SurfaceWind,
		res.GoverningSurfaceWindKt,
		float64(in.Minima.Data.SurfaceWindGreenMaxKt),
		in.Rules.SurfaceWindSafetyRedKt(),
		wctx,
		windGapReason,
		hasOwnOrRefSource,
		staleAt,
		inputIDs,
	)
}

func buildGustSpreadFinding(
	icao string,
	res crosswind.EvalResult,
	in EvalInput,
	wctx *aerodromeWeatherContext,
	windGapReason string,
	hasOwnOrRefSource bool,
	staleAt *time.Time,
	inputIDs []uuid.UUID,
) Finding {
	return buildScalarWindFinding(
		icao,
		rules.CheckGustSpread,
		res.GustSpread,
		res.GoverningGustSpreadKt,
		float64(in.Minima.Data.GustSpreadGreenMaxKt),
		in.Rules.GustSpreadSafetyRedKt(),
		wctx,
		windGapReason,
		hasOwnOrRefSource,
		staleAt,
		inputIDs,
	)
}

func finalizeWindCheck(
	check crosswind.CheckResult,
	wctx *aerodromeWeatherContext,
	windGapReason string,
	seedInvalid bool,
	seedCapReason string,
	hasOwnOrRefSource bool,
	targetICAO string,
) (string, *string, string) {
	rating := check.Rating
	var subType *string
	if check.SubType != "" {
		s := check.SubType
		subType = &s
	}

	reason := check.Reason
	if check.StationICAO != "" {
		srcKind := resolveWindSourceKind(check)
		if check.Period != "" {
			// the period names the probability group
			reason = strings.Replace(reason, " (PROB30/40)", "", 1)
		}
		src := formatSourceWithSub(check.StationICAO, srcKind, targetICAO, wctx) +
			periodSuffix(check.Rating, check.Period)
		reason = fmt.Sprintf("%s (%s)", reason, src)
	}

	if gap := wctx.gapCapReason(rules.CheckSurfaceWind); rating == RatingGreen && gap != "" {
		rating = RatingPurple
		s := SubTypeIncomplete
		subType = &s
		reason = fmt.Sprintf("%s: %s", reason, gap)
	}
	if rating == RatingGreen && !hasOwnOrRefSource {
		rating = RatingPurple
		s := SubTypeIncomplete
		subType = &s
		reason = fmt.Sprintf("%s: only %s station %s available",
			reason, distantNameOf(wctx, check.StationICAO), check.StationICAO)
	}
	if rating == RatingGreen && windGapReason != "" {
		rating = RatingPurple
		s := SubTypeIncomplete
		subType = &s
		reason = fmt.Sprintf("%s: %s", reason, windGapReason)
	}
	if rating == RatingGreen && seedInvalid {
		rating = RatingPurple
		s := SubTypeIncomplete
		subType = &s
		if seedCapReason == "" {
			seedCapReason = reasonSeedOutsideValidity
		}
		reason = fmt.Sprintf("%s: %s", reason, seedCapReason)
	}
	// a cap which has a headline of its own replaces the values of a green check
	if check.Rating == RatingGreen && rating == RatingPurple {
		gap := cmp.Or(wctx.gapCapReason(rules.CheckSurfaceWind), windGapReason)
		if headline, ok := wctx.headline(rules.CheckSurfaceWind, gap); ok {
			reason = headline
		}
	}
	return rating, subType, reason
}

func resolveWindSourceKind(check crosswind.CheckResult) string {
	if !strings.HasPrefix(check.SourceKind, "taf") {
		return sourceMetar
	}
	return sourceTaf
}

func buildCrosswindValuesMap(
	res crosswind.EvalResult,
	in EvalInput,
) map[string]any {
	vals := map[string]any{
		valKeyChosenDesignator:        res.ChosenDesignator,
		"reciprocal_designator":       reciprocalDesignator(res.ChosenDesignator),
		valKeyHeadingTrueDeg:          res.HeadingTrueDeg,
		valKeyHeadingSource:           res.HeadingSource,
		"steady_crosswind_kt":         res.Components.SteadyCrosswindKt,
		"steady_crosswind_display_kt": res.Components.CrosswindDisplayKt,
		"crosswind_side":              res.Components.CrosswindSide,
		"steady_headwind_kt":          res.Components.SteadyHeadwindKt,
		"steady_headwind_display_kt":  res.Components.HeadwindDisplayKt,
		valKeySteadyTailwind:          res.Components.SteadyTailwindKt,
		valKeySteadyTWDisplay:         res.Components.TailwindDisplayKt,
		valKeyPersonalLimitKt:         float64(in.Minima.Data.CrosswindGreenMaxKt),
		"assumed_reason":              res.AssumedReason,
		valKeyStationICAO:             res.Crosswind.StationICAO,
		valKeyStationCategory:         res.Crosswind.StationCategory,
		"runway_ends":                 buildRunwayEndsPayload(res.RunwayEvaluations),
	}

	applyGustComponentValues(vals, res.Components)
	applyChosenRunwayMeta(vals, res.RunwayEvaluations, res.ChosenDesignator)
	applyPrimaryWindValues(vals, res.GoverningWind)

	if in.Aircraft != nil {
		redLimit := max(0.0, in.Aircraft.MaxDemoCrosswindKt-in.Rules.AircraftCrosswindRedMarginKt())
		vals["poh_limit_kt"] = in.Aircraft.MaxDemoCrosswindKt
		vals[valKeyRedLimitKt] = redLimit
		vals["unverified_aircraft"] = in.Aircraft.TypeUnverified
	}
	return vals
}

func applyGustComponentValues(vals map[string]any, comp crosswind.ComponentValues) {
	if comp.GustCrosswindKt != nil {
		vals["gust_crosswind_kt"] = *comp.GustCrosswindKt
	}
	if comp.GustCrosswindDisplayKt != nil {
		vals["gust_crosswind_display_kt"] = *comp.GustCrosswindDisplayKt
	}
	if comp.GustTailwindKt != nil {
		vals["gust_tailwind_kt"] = *comp.GustTailwindKt
	}
	if comp.GustTailwindDisplayKt != nil {
		vals["gust_tailwind_display_kt"] = *comp.GustTailwindDisplayKt
	}
}

func applyChosenRunwayMeta(vals map[string]any, evals []crosswind.RunwayEvaluation, designator string) {
	for _, ev := range evals {
		if ev.Runway.Designator != designator {
			continue
		}
		if ev.Runway.Surface != "" {
			vals["surface"] = ev.Runway.Surface
		}
		if ev.Runway.LengthM > 0 {
			vals["length_m"] = ev.Runway.LengthM
		}
		return
	}
}

func applyPrimaryWindValues(vals map[string]any, primaryWind *crosswind.WindInput) {
	if primaryWind == nil {
		return
	}
	vals["is_calm"] = primaryWind.IsCalm
	vals["is_variable"] = primaryWind.IsVariable
	if primaryWind.DirTrueDeg != nil {
		vals["wind_dir_true_deg"] = *primaryWind.DirTrueDeg
	}
	if primaryWind.SpeedKt != nil {
		vals["wind_speed_kt"] = *primaryWind.SpeedKt
	}
	if primaryWind.GustKt != nil {
		vals["wind_gust_kt"] = *primaryWind.GustKt
	}
	if primaryWind.VarFromDeg != nil {
		vals["var_from_deg"] = *primaryWind.VarFromDeg
	}
	if primaryWind.VarToDeg != nil {
		vals["var_to_deg"] = *primaryWind.VarToDeg
	}
}

func buildRunwayEndsPayload(evals []crosswind.RunwayEvaluation) []map[string]any {
	ends := make([]map[string]any, 0, len(evals))
	for _, ev := range evals {
		if ev.Runway.TrueHeading == nil {
			continue
		}
		item := map[string]any{
			"designator":                  ev.Runway.Designator,
			"reciprocal":                  reciprocalDesignator(ev.Runway.Designator),
			valKeyHeadingTrueDeg:          *ev.Runway.TrueHeading,
			valKeyHeadingSource:           ev.Runway.HeadingSource,
			"steady_crosswind_kt":         ev.Components.SteadyCrosswindKt,
			"steady_crosswind_display_kt": ev.Components.CrosswindDisplayKt,
			"crosswind_side":              ev.Components.CrosswindSide,
			"steady_headwind_kt":          ev.Components.SteadyHeadwindKt,
			"steady_headwind_display_kt":  ev.Components.HeadwindDisplayKt,
			valKeySteadyTailwind:          ev.Components.SteadyTailwindKt,
			valKeySteadyTWDisplay:         ev.Components.TailwindDisplayKt,
			"surface":                     ev.Runway.Surface,
			"length_m":                    ev.Runway.LengthM,
			"rating":                      ev.Crosswind.Rating,
			"exceeds_red":                 ev.Crosswind.ExceedsRed,
		}
		if ev.Crosswind.SubType != "" {
			item["sub_type"] = ev.Crosswind.SubType
		}
		applyGustComponentValues(item, ev.Components)
		ends = append(ends, item)
	}
	return ends
}

func buildEstimatedHeadingNote(icao string, res crosswind.EvalResult) *Finding {
	if res.HeadingSource == crosswind.HeadingSourceEstimated && res.ChosenDesignator != "" {
		f := makeEstimatedHeadingNoteFinding(icao, res.ChosenDesignator, res.HeadingTrueDeg)
		return &f
	}
	if len(res.Notes) > 0 {
		n := res.Notes[0]
		f := makeEstimatedHeadingNoteFinding(icao, n.Designator, n.NominalHeadingDeg)
		return &f
	}
	return nil
}

func makeEstimatedHeadingNoteFinding(icao, designator string, nominalHeadingDeg float64) Finding {
	noteID := NoteIDEstimatedHeading
	recip := reciprocalDesignator(designator)
	pairLabel := designator
	headingPair := fmt.Sprintf("%.0f", nominalHeadingDeg)
	const fullCircleDeg = 360
	if recip != "" {
		pairLabel = designator + "/" + recip
		recipDeg := int(nominalHeadingDeg+reciprocalHalfCircle) % fullCircleDeg
		headingPair = fmt.Sprintf("%03.0f/%03d", nominalHeadingDeg, recipDeg)
	}
	return Finding{
		ID:      mustUUIDv7(),
		Kind:    KindNote,
		NoteID:  &noteID,
		Subject: icao,
		Rating:  nil,
		Reason: fmt.Sprintf(
			"RWY %s direction estimated (%s deg T +/-%d deg): not published in reference data",
			pairLabel,
			headingPair,
			estimatedHeadingBandDeg,
		),
		Values: map[string]any{
			valKeyChosenDesignator: designator,
			valKeyHeadingTrueDeg:   nominalHeadingDeg,
			valKeyHeadingSource:    crosswind.HeadingSourceEstimated,
			"band_deg":             estimatedHeadingBandDeg,
		},
		InputIDs: []uuid.UUID{},
	}
}

func reciprocalDesignator(designator string) string {
	d := strings.ToUpper(strings.TrimSpace(designator))
	if len(d) < reciprocalDigitsMinLen {
		return ""
	}
	num, err := strconv.Atoi(d[:reciprocalDigitsMinLen])
	if err != nil || num < 1 || num > reciprocalModRunway {
		return ""
	}
	recipNum := num + reciprocalRunwayShift
	if recipNum > reciprocalModRunway {
		recipNum -= reciprocalModRunway
	}
	suffix := d[reciprocalDigitsMinLen:]
	switch suffix {
	case "L":
		suffix = "R"
	case "R":
		suffix = "L"
	}
	return fmt.Sprintf("%02d%s", recipNum, suffix)
}
