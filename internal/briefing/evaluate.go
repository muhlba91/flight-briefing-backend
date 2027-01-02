package briefing

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// Evaluate deterministically evaluates weather, runway wind, and daylight checks across all
// target aerodromes of a quick check or route flight.
// in: Complete deterministic evaluation inputs using an injected clock and validated rules.
func Evaluate(in EvalInput) (EvalResult, error) {
	if in.Rules == nil {
		return EvalResult{}, ErrNilRules
	}

	first, last := checkedSpan(in)
	seedInvalid, seedCapReason, seedNC, seedMissing := checkSeedValidity(in.Seed, first, last)
	seedStaleAt := seedValidityEndTimestamp(in.Seed.ValidTo)
	pastWindow := isPastDepartureWindow(in)

	allInputs := make([]SnapshotInput, 0)
	allFindings := make([]Finding, 0)
	runtimeNotChecked, missingItems := initGlobalEvalGaps(in, pastWindow, seedNC, seedMissing)
	depAerodrome := findDepartureDaylightAerodrome(in.Aerodromes)

	for _, ad := range in.Aerodromes {
		if ad.SameAsDestination {
			runtimeNotChecked = append(runtimeNotChecked, aerodromeItem(ad, fmt.Sprintf(
				"Alternate aerodrome (%s): the destination, so no other aerodrome is planned for a diversion",
				ad.Aerodrome.ICAO,
			), ReasonNotProvided))
			continue
		}
		if ad.OutOfSeed || ad.NoArrivalTime {
			item, missing := unratedAerodromeGap(ad)
			runtimeNotChecked = append(runtimeNotChecked, item)
			missingItems = append(missingItems, missing)
			continue
		}

		adInputs, adFindings, adNC, adMissing, err := evaluateAerodrome(
			ad,
			depAerodrome,
			in,
			seedInvalid,
			seedCapReason,
			seedStaleAt,
		)
		if err != nil {
			return EvalResult{}, err
		}
		allInputs = append(allInputs, adInputs...)
		allFindings = append(allFindings, adFindings...)
		runtimeNotChecked = append(runtimeNotChecked, adNC...)
		missingItems = append(missingItems, adMissing...)
	}
	if in.FlightKind == FlightKindRoute {
		runtimeNotChecked = append(runtimeNotChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   itemBetweenAerodromes,
			Reason: ReasonLaterPhase,
		})
		// their arrival times follow from ETD alone, so a departure far from it is not covered
		if window := in.Rules.Defaults.ETAWindowMin; in.ETDBeforeMin > window || in.ETDAfterMin > window {
			runtimeNotChecked = append(runtimeNotChecked, NotCheckedItem{
				ID: mustUUIDv7(),
				Item: fmt.Sprintf(
					"Destination and alternate for a departure more than %d min before or after ETD",
					window,
				),
				Reason: ReasonNotProvided,
			})
		}
	}

	if pastWindow {
		capPastDepartureWindowFindings(allFindings)
	}
	allInputs = holdEarlier(in, allFindings, allInputs)

	SortFindings(allFindings)
	overall, aerodromes, deciding, err := rateFlight(in.Aerodromes, allFindings, pastWindow)
	if err != nil {
		return EvalResult{}, err
	}

	notChecked := buildNotCheckedList(runtimeNotChecked, in.Rules)
	result := EvalResult{
		Overall:       overall,
		AutoDirection: overall,
		InputsStatus:  buildInputsStatus(allFindings, missingItems, notChecked, allInputs, in.NowUTC),
		OldestInputAt: computeOldestInputAt(allInputs),
		Computed:      buildComputedMetadata(in),
		Inputs:        allInputs,
		Findings:      allFindings,
		NotChecked:    notChecked,
		References:    buildSnapshotReferences(in),
	}
	if in.FlightKind == FlightKindRoute {
		result.Aerodromes, result.Deciding = aerodromes, deciding
		// stored with the snapshot, which keeps the times it used
		result.Computed[computedAerodromes], result.Computed[computedDeciding] = aerodromes, deciding
	}
	return result, nil
}

// rateFlight is the one place which decides the overall rating from the aerodromes. The first one in flight order
// with the worst rating decides. A finding which no rated part of the flight takes is an error, as it would not count.
func rateFlight(
	aerodromes []AerodromeEvalInput,
	findings []Finding,
	pastWindow bool,
) (Direction, []AerodromeRating, *DecidingAerodrome, error) {
	rated := make(map[string]bool, len(aerodromes))
	for _, ad := range aerodromes {
		if !ad.SameAsDestination && !ad.OutOfSeed && !ad.NoArrivalTime {
			rated[ad.Role] = true
		}
	}
	for _, f := range findings {
		if f.SubjectRole == nil || !rated[*f.SubjectRole] {
			return Direction{}, nil, nil, fmt.Errorf("%w: subject %q, role %q",
				errUnratedFinding, f.Subject, deref(f.SubjectRole))
		}
	}

	overall, worst := AggregateDirection(nil), -1
	ratings := make([]AerodromeRating, 0, len(aerodromes))
	var deciding *DecidingAerodrome
	for _, ad := range aerodromes {
		if ad.SameAsDestination {
			continue
		}
		rank, direction := rateAerodrome(ad, findings)
		if pastWindow && direction.Rating == RatingGreen {
			sub := SubTypeIncomplete
			rank, direction = dirRankIncomplete, Direction{Rating: RatingPurple, SubType: &sub}
		}
		ratings = append(ratings, aerodromeRating(ad, direction))
		if rank > worst {
			worst, overall = rank, direction
			deciding = &DecidingAerodrome{Role: ad.Role, Subject: ad.Aerodrome.ICAO}
		}
	}
	return overall, ratings, deciding, nil
}

// rateAerodrome returns the direction of an aerodrome and its rank in the order of AggregateDirection.
func rateAerodrome(ad AerodromeEvalInput, findings []Finding) (int, Direction) {
	if ad.OutOfSeed || ad.NoArrivalTime {
		// without data of the alternate the flight can still go ahead, without that of departure or destination
		// nothing is known
		if ad.Role == RoleAlternate {
			sub := SubTypeIncomplete
			return dirRankIncomplete, Direction{Rating: RatingPurple, SubType: &sub}
		}
		return dirRankUnknown, Direction{Rating: RatingUnknown}
	}
	return worstCheck(slices.DeleteFunc(slices.Clone(findings), func(f Finding) bool {
		return f.SubjectRole == nil || *f.SubjectRole != ad.Role
	}))
}

func aerodromeRating(ad AerodromeEvalInput, direction Direction) AerodromeRating {
	rating := AerodromeRating{
		Role:          ad.Role,
		Subject:       ad.Aerodrome.ICAO,
		ReferenceData: !ad.OutOfSeed,
		Rating:        direction,
	}
	if ad.Name != "" {
		rating.Name = &ad.Name
	}
	if !ad.TargetTime.IsZero() {
		target, start, end := ad.TargetTime.UTC(), ad.WindowStart.UTC(), ad.WindowEnd.UTC()
		rating.TimeUTC, rating.WindowStart, rating.WindowEnd = &target, &start, &end
	}
	return rating
}

func aerodromeItem(ad AerodromeEvalInput, item, reason string) NotCheckedItem {
	return NotCheckedItem{
		ID:          mustUUIDv7(),
		Item:        item,
		Subject:     &ad.Aerodrome.ICAO,
		SubjectRole: &ad.Role,
		Reason:      reason,
	}
}

func unratedAerodromeGap(ad AerodromeEvalInput) (NotCheckedItem, InputsStatusMissingItem) {
	label := strings.ToUpper(ad.Role[:1]) + ad.Role[1:]
	if ad.OutOfSeed {
		return aerodromeItem(ad, fmt.Sprintf(
			"%s aerodrome (%s): outside verified reference data", label, ad.Aerodrome.ICAO,
		), ReasonMissing), InputsStatusMissingItem{
			Subject:     ad.Aerodrome.ICAO,
			Source:      sourceReference,
			SubjectRole: &ad.Role,
			Status:      InputStatusMissing,
		}
	}
	return aerodromeItem(ad, fmt.Sprintf(
		"%s aerodrome (%s): no arrival time, the aircraft has no usable cruise speed", label, ad.Aerodrome.ICAO,
	), ReasonNotProvided), InputsStatusMissingItem{
		Subject:     ad.Aerodrome.ICAO,
		Source:      sourceAircraft,
		SubjectRole: &ad.Role,
		Status:      InputStatusNotProvided,
	}
}

func initGlobalEvalGaps(
	in EvalInput,
	pastWindow bool,
	seedNC *NotCheckedItem,
	seedMissing *InputsStatusMissingItem,
) ([]NotCheckedItem, []InputsStatusMissingItem) {
	runtimeNotChecked := make([]NotCheckedItem, 0)
	missingItems := make([]InputsStatusMissingItem, 0)
	if pastWindow {
		runtimeNotChecked = append(runtimeNotChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   reasonPastDepWindow,
			Reason: ReasonStale,
		})
	}
	if seedNC != nil {
		runtimeNotChecked = append(runtimeNotChecked, *seedNC)
	}
	if seedMissing != nil {
		missingItems = append(missingItems, *seedMissing)
	}
	if in.Aircraft != nil && in.Aircraft.RegUnverified {
		runtimeNotChecked = append(runtimeNotChecked, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   fmt.Sprintf("aircraft registration profile %s (unverified)", in.Aircraft.Registration),
			Reason: ReasonMissing,
		})
	}
	return runtimeNotChecked, missingItems
}

func findDepartureDaylightAerodrome(aerodromes []AerodromeEvalInput) *daylight.Aerodrome {
	for _, ad := range aerodromes {
		if ad.Role == RoleDeparture || ad.Role == RoleQuickCheck {
			cp := daylight.Aerodrome{
				ICAO: ad.Aerodrome.ICAO,
				Lat:  ad.Aerodrome.Lat,
				Lon:  ad.Aerodrome.Lon,
			}
			return &cp
		}
	}
	return nil
}

func evaluateAerodrome(
	ad AerodromeEvalInput,
	depAerodrome *daylight.Aerodrome,
	in EvalInput,
	seedInvalid bool,
	seedCapReason string,
	seedStaleAt *time.Time,
) ([]SnapshotInput, []Finding, []NotCheckedItem, []InputsStatusMissingItem, error) {
	wctx := prepareAerodromeWeather(ad, in)
	findings := make([]Finding, 0)
	// before the unchecked items are taken over, as it names the hazards in those of stale reports
	notes, notesErr := reportUnratedMetars(&wctx, in)
	if notesErr != nil {
		return nil, nil, nil, nil, notesErr
	}
	notChecked := append([]NotCheckedItem(nil), wctx.notChecked...)

	weatherFindings, weatherNC := evaluateNonWindWeatherChecks(&wctx, in, seedInvalid, seedCapReason)
	applyViaStations(weatherFindings, &wctx)
	findings = append(findings, weatherFindings...)
	notChecked = append(notChecked, weatherNC...)

	windFindings, windNC, windErr := evaluateWindChecks(&wctx, in, seedInvalid, seedCapReason, seedStaleAt)
	if windErr != nil {
		return nil, nil, nil, nil, windErr
	}
	findings = append(findings, windFindings...)
	notChecked = append(notChecked, windNC...)
	notes = append(notes, reportDistantForecast(&wctx)...)
	stationNotes, stationNotesErr := reportOtherStations(&wctx, in)
	if stationNotesErr != nil {
		return nil, nil, nil, nil, stationNotesErr
	}
	notes = append(notes, stationNotes...)
	notChecked = append(notChecked, listMissingSensors(&wctx, in.Minima.Data.TempDewpointSpreadGreenMinC)...)

	endRatings(findings, &wctx, in)
	markLimitedChecks(findings, &wctx)
	notes = append(notes, noteOverdueForecasts(findings, &wctx, in)...)
	notes = append(notes, noteOffDayForecasts(findings, &wctx, in)...)

	findings = append(findings, evaluateAerodromeDaylight(ad, depAerodrome, in, seedInvalid, seedCapReason))
	findings = append(findings, notes...)
	findings = append(findings, reportAfterWindowHazards(&wctx, in)...)
	for i := range findings {
		findings[i].SubjectRole = &ad.Role
	}
	for i := range wctx.inputs {
		wctx.inputs[i].SubjectRole = &ad.Role
	}
	for i := range notChecked {
		notChecked[i].Subject, notChecked[i].SubjectRole = &ad.Aerodrome.ICAO, &ad.Role
	}
	for i := range wctx.missingItems {
		wctx.missingItems[i].SubjectRole = &ad.Role
	}
	return wctx.inputs, findings, notChecked, wctx.missingItems, nil
}

// checkedSpan returns the first and the last time which any check of the flight reads reference data for.
func checkedSpan(in EvalInput) (time.Time, time.Time) {
	first, last := in.ETD, in.ETD
	for _, ad := range in.Aerodromes {
		if ad.SameAsDestination || ad.OutOfSeed || ad.NoArrivalTime {
			continue
		}
		if !ad.WindowStart.IsZero() && ad.WindowStart.Before(first) {
			first = ad.WindowStart
		}
		if ad.WindowEnd.After(last) {
			last = ad.WindowEnd
		}
	}
	return first, last
}

func checkSeedValidity(
	seed SeedInfo,
	firstUTC, lastUTC time.Time,
) (bool, string, *NotCheckedItem, *InputsStatusMissingItem) {
	if !seed.Enabled {
		return invalidSeedOutcome(
			"Aerodrome and runway reference data (disabled)",
			ReasonMissing,
			InputStatusMissing,
			"reference seed disabled",
		)
	}
	switch seed.Status {
	case InputStatusMissing:
		return invalidSeedOutcome(
			itemSeedDataUnavailable,
			ReasonMissing,
			InputStatusMissing,
			"reference seed unavailable",
		)
	case InputStatusFailed:
		return invalidSeedOutcome(
			"Aerodrome and runway reference data (refresh failed)",
			ReasonMissing,
			InputStatusFailed,
			"reference seed refresh failed",
		)
	case seedStatusRunning:
		return invalidSeedOutcome(
			"Aerodrome and runway reference data (refresh running)",
			ReasonNotYetAvailable,
			InputStatusNotYetAvailable,
			"reference seed refresh in progress",
		)
	}
	if seed.ValidFrom == nil || seed.ValidTo == nil {
		return invalidSeedOutcome(
			itemSeedDataUnavailable,
			ReasonMissing,
			InputStatusMissing,
			"reference seed unavailable",
		)
	}

	validFrom := truncateToUTCDate(*seed.ValidFrom)
	validTo := truncateToUTCDate(*seed.ValidTo)

	if truncateToUTCDate(firstUTC).Before(validFrom) || truncateToUTCDate(lastUTC).After(validTo) {
		return invalidSeedOutcome(
			fmt.Sprintf(
				"Aerodrome and runway reference data (edition %s outside validity %s to %s)",
				seed.Edition,
				validFrom.Format(time.DateOnly),
				validTo.Format(time.DateOnly),
			),
			ReasonStale,
			InputStatusStale,
			reasonSeedOutsideValidity,
		)
	}
	if seed.Status == InputStatusStale {
		item := "Aerodrome and runway reference data (stale)"
		if seed.Edition != "" {
			item = fmt.Sprintf("Aerodrome and runway reference data (edition %s stale)", seed.Edition)
		}
		return invalidSeedOutcome(item, ReasonStale, InputStatusStale, "reference seed stale")
	}
	if seed.Status != InputStatusOK {
		return invalidSeedOutcome(
			fmt.Sprintf("Aerodrome and runway reference data (status %s)", seed.Status),
			ReasonStale,
			InputStatusStale,
			fmt.Sprintf("reference seed status %s", seed.Status),
		)
	}
	return false, "", nil, nil
}

func invalidSeedOutcome(
	item string,
	ncReason string,
	missingStatus string,
	capReason string,
) (bool, string, *NotCheckedItem, *InputsStatusMissingItem) {
	nc := NotCheckedItem{
		ID:     mustUUIDv7(),
		Item:   item,
		Reason: ncReason,
	}
	mi := InputsStatusMissingItem{
		Subject: seedSourceName,
		Source:  sourceReference,
		Status:  missingStatus,
	}
	return true, capReason, &nc, &mi
}

func evaluateAerodromeDaylight(
	ad AerodromeEvalInput,
	depAerodrome *daylight.Aerodrome,
	in EvalInput,
	seedInvalid bool,
	seedCapReason string,
) Finding {
	icao := ad.Aerodrome.ICAO
	dlRes := daylight.Evaluate(buildDaylightEvalInput(ad, depAerodrome, in))

	rating := dlRes.Rating
	var subType *string
	reason := dlRes.Reason
	if rating == RatingGreen && seedInvalid {
		rating = RatingPurple
		s := SubTypeIncomplete
		subType = &s
		if seedCapReason == "" {
			seedCapReason = reasonSeedOutsideValidity
		}
		reason = fmt.Sprintf("%s: %s", reason, seedCapReason)
	}

	var basis *string
	if dlRes.Basis != "" {
		b := dlRes.Basis
		basis = &b
	}

	vals := map[string]any{
		"margin_before_ecet_min":     dlRes.MarginBeforeECETMin,
		"margin_before_ecet_min_raw": dlRes.MarginBeforeECETMinRaw,
		"in_civil_twilight":          dlRes.InCivilTwilight,
	}
	// a takeoff has no sunset margin, so the app shows none
	if ad.Role != RoleDeparture {
		vals["margin_before_sunset_min"] = dlRes.MarginBeforeSunsetMin
		vals["margin_before_sunset_min_raw"] = dlRes.MarginBeforeSunsetMinRaw
		vals["margin_display"] = dlRes.MarginDisplay
	}
	if dlRes.LatestTakeoff != nil {
		vals["latest_takeoff_utc"] = dlRes.LatestTakeoff.UTC().Format(time.RFC3339)
	}
	if !dlRes.ArrSun.BCMT.IsZero() {
		vals["bcmt_utc"] = dlRes.ArrSun.BCMT.UTC().Format(time.RFC3339)
		vals["sunrise_utc"] = dlRes.ArrSun.Sunrise.UTC().Format(time.RFC3339)
		vals["sunset_utc"] = dlRes.ArrSun.Sunset.UTC().Format(time.RFC3339)
		vals["ecet_utc"] = dlRes.ArrSun.ECET.UTC().Format(time.RFC3339)
		vals["bcmt_display"] = dlRes.ArrSun.BCMTDisplay
		vals["sunrise_display"] = dlRes.ArrSun.SunriseDisplay
		vals["sunset_display"] = dlRes.ArrSun.SunsetDisplay
		vals["ecet_display"] = dlRes.ArrSun.ECETDisplay
	}

	code := rules.CheckDaylight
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
		StaleAt:   dlRes.StaleAt,
		InputIDs:  []uuid.UUID{},
	}
}

func buildDaylightEvalInput(
	ad AerodromeEvalInput,
	depAerodrome *daylight.Aerodrome,
	in EvalInput,
) daylight.EvalInput {
	curAD := daylight.Aerodrome{
		ICAO: ad.Aerodrome.ICAO,
		Lat:  ad.Aerodrome.Lat,
		Lon:  ad.Aerodrome.Lon,
	}
	dlIn := daylight.EvalInput{
		ETD:                  in.ETD.UTC(),
		SunsetGreenMarginMin: in.Rules.DaylightSunsetMarginMin(),
		SeedValidTo:          in.Seed.ValidTo,
		TimeDisplay:          in.TimeDisplay,
	}
	switch {
	case in.FlightKind == FlightKindQuickCheck || ad.Role == RoleQuickCheck || ad.Role == RoleDeparture:
		dlIn.Dep = curAD
		if ad.Role == RoleDeparture {
			dlIn.FlightKind = daylight.FlightKindDeparture
			dlIn.Arrivals = takeoffArrivals(in)
		} else {
			dlIn.FlightKind = daylight.FlightKindQuickCheck
			dlIn.ETDBeforeMin = in.ETDBeforeMin
			dlIn.ETDAfterMin = in.ETDAfterMin
		}
	default:
		dep := curAD
		if depAerodrome != nil {
			dep = *depAerodrome
		}
		target := ad.TargetTime.UTC()
		dlIn.FlightKind = daylight.FlightKindRoute
		dlIn.Dep = dep
		dlIn.Arr = &curAD
		dlIn.ETA = &target
	}
	return dlIn
}

// takeoffArrivals returns the destination and alternate which bound the latest takeoff. It returns none when one of
// them has no arrival time or no data, as the takeoff would be bound without it.
func takeoffArrivals(in EvalInput) []daylight.Arrival {
	var arrivals []daylight.Arrival
	for _, ad := range in.Aerodromes {
		if (ad.Role != RoleDestination && ad.Role != RoleAlternate) || ad.SameAsDestination {
			continue
		}
		if ad.OutOfSeed || ad.NoArrivalTime {
			return nil
		}
		arrivals = append(arrivals, daylight.Arrival{
			Aerodrome: daylight.Aerodrome{ICAO: ad.Aerodrome.ICAO, Lat: ad.Aerodrome.Lat, Lon: ad.Aerodrome.Lon},
			AirTime:   ad.TargetTime.Sub(in.ETD),
		})
	}
	return arrivals
}

func computeOldestInputAt(inputs []SnapshotInput) *time.Time {
	var oldest *time.Time
	for _, inp := range inputs {
		if inp.Status != InputStatusOK {
			continue
		}
		if inp.Source != sourceMetar && inp.Source != sourceTaf {
			continue
		}
		t := inp.FetchedAt.UTC()
		if oldest == nil || t.Before(*oldest) {
			cp := t
			oldest = &cp
		}
	}
	return oldest
}

func buildNotCheckedList(runtimeItems []NotCheckedItem, r *rules.Rules) []NotCheckedItem {
	seen := make(map[string]struct{}, len(runtimeItems))
	out := make([]NotCheckedItem, 0, len(r.LaterFeatures))

	for _, item := range runtimeItems {
		key := item.Reason + "|" + item.Item + "|" + deref(item.Subject) + "|" + deref(item.SubjectRole)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	for _, lf := range r.LaterFeatures {
		out = append(out, NotCheckedItem{
			ID:     mustUUIDv7(),
			Item:   lf.Item,
			Reason: lf.Reason,
		})
	}
	return out
}

// carriedParts names in the summary each report which was carried over, once per station and type.
func carriedParts(inputs []SnapshotInput) []string {
	var parts []string
	for _, input := range inputs {
		if !input.CarriedOver {
			continue
		}
		part := fmt.Sprintf("%s %s not fetched, earlier report used", *input.StationICAO, strings.ToUpper(input.Source))
		if !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	return parts
}

func buildInputsStatus(
	findings []Finding,
	missingItems []InputsStatusMissingItem,
	notChecked []NotCheckedItem,
	inputs []SnapshotInput,
	now time.Time,
) InputsStatus {
	laterPhaseCount := 0
	for _, item := range notChecked {
		if item.Reason == ReasonLaterPhase {
			laterPhaseCount++
		}
	}

	degraded := 0
	limited := map[string]int{}
	for _, f := range findings {
		if f.Kind != KindCheck || f.Rating == nil {
			continue
		}
		if *f.Rating == RatingUnknown || (f.SubType != nil && *f.SubType == SubTypeIncomplete) {
			degraded++
			if f.limitedBy != "" {
				limited[f.limitedBy]++
			}
		}
	}

	// aerodromes can share a station and with it the gap
	missing := make([]InputsStatusMissingItem, 0, len(missingItems))
	for _, item := range missingItems {
		if !slices.ContainsFunc(missing, func(m InputsStatusMissingItem) bool { return reflect.DeepEqual(m, item) }) {
			missing = append(missing, item)
		}
	}
	further := append(carriedParts(inputs), limitedParts(limited)...)
	return InputsStatus{
		DegradedChecks:  degraded,
		MissingInputs:   missing,
		LaterPhaseCount: laterPhaseCount,
		Summary:         formatInputsStatusSummary(missing, further, laterPhaseCount, now),
	}
}

func formatInputsStatusSummary(
	missing []InputsStatusMissingItem,
	further []string,
	laterCount int,
	now time.Time,
) string {
	parts := make([]string, 0, len(missing)+1)
	for _, m := range missing {
		part := fmt.Sprintf("%s %s %s", m.Subject, strings.ToUpper(m.Source), strings.ReplaceAll(m.Status, "_", " "))
		if m.ExpectedAt != nil {
			part += ", expected " + formatExpected(*m.ExpectedAt, now)
		}
		if m.Substitute != nil && *m.Substitute != "" {
			part += fmt.Sprintf(" (using %s)", *m.Substitute)
		}
		// two aerodromes which share a station have an item each and name it once
		if !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	parts = append(parts, further...)
	if len(parts) == 0 {
		parts = append(parts, "All active weather inputs current")
	}
	parts = append(parts, fmt.Sprintf("%d planned checks not included yet", laterCount))
	return strings.Join(parts, "; ")
}

func buildSnapshotReferences(in EvalInput) []SnapshotReference {
	const maxStaticRefs = 5
	refs := make([]SnapshotReference, 0, maxStaticRefs)

	if in.Seed.ID != nil || in.Seed.Edition != "" {
		edition := in.Seed.Edition
		refs = append(refs, SnapshotReference{
			ID:        mustUUIDv7(),
			Kind:      ReferenceKindReference,
			RefID:     in.Seed.ID,
			Label:     in.Seed.Edition,
			Hash:      in.Seed.Hash,
			Edition:   &edition,
			ValidFrom: in.Seed.ValidFrom,
			ValidTo:   in.Seed.ValidTo,
		})
	}

	if in.Minima.RevID != nil {
		refs = append(refs, SnapshotReference{
			ID:    mustUUIDv7(),
			Kind:  ReferenceKindProfile,
			RefID: in.Minima.RevID,
			Label: "personal_minima",
			Hash:  in.Minima.Hash,
		})
	}

	if in.Aircraft != nil {
		typeRevID := in.Aircraft.TypeRevID
		refs = append(refs, SnapshotReference{
			ID:         mustUUIDv7(),
			Kind:       ReferenceKindProfile,
			RefID:      &typeRevID,
			Label:      "aircraft_type:" + in.Aircraft.TypeCode,
			Hash:       in.Aircraft.TypeRevHash,
			Unverified: in.Aircraft.TypeUnverified,
		})

		regRevID := in.Aircraft.RegRevID
		refs = append(refs, SnapshotReference{
			ID:         mustUUIDv7(),
			Kind:       ReferenceKindProfile,
			RefID:      &regRevID,
			Label:      "registration:" + in.Aircraft.Registration,
			Hash:       in.Aircraft.RegRevHash,
			Unverified: in.Aircraft.RegUnverified,
		})
	}

	refs = append(refs, SnapshotReference{
		ID:    mustUUIDv7(),
		Kind:  ReferenceKindRules,
		Label: in.Rules.Jurisdiction + "/" + in.Rules.Version,
		Hash:  in.Rules.SHA256,
	})
	return refs
}

func buildComputedMetadata(in EvalInput) map[string]any {
	computed := map[string]any{
		"evaluated_at":       in.NowUTC.UTC().Format(time.RFC3339),
		"flight_kind":        in.FlightKind,
		"rules_jurisdiction": in.Rules.Jurisdiction,
		"rules_version":      in.Rules.Version,
	}
	if in.Seed.Edition != "" {
		computed["seed_edition"] = in.Seed.Edition
	}
	if in.Seed.ValidFrom != nil {
		computed["seed_valid_from"] = truncateToUTCDate(*in.Seed.ValidFrom).Format(time.DateOnly)
	}
	if in.Seed.ValidTo != nil {
		computed["seed_valid_to"] = truncateToUTCDate(*in.Seed.ValidTo).Format(time.DateOnly)
	}
	return computed
}

func isPastDepartureWindow(in EvalInput) bool {
	if in.PastDepartureWindow {
		return true
	}
	if in.ETD.IsZero() || in.NowUTC.IsZero() || in.ETDAfterMin < 0 {
		return false
	}
	return in.ETD.UTC().Add(time.Duration(in.ETDAfterMin) * time.Minute).Before(in.NowUTC.UTC())
}

func capPastDepartureWindowFindings(findings []Finding) {
	for i := range findings {
		if findings[i].Kind != KindCheck {
			continue
		}
		capRunwayEndsGreenToPurple(findings[i].Values)
		if findings[i].Rating == nil || *findings[i].Rating != RatingGreen {
			continue
		}
		rating := RatingPurple
		sub := SubTypeIncomplete
		findings[i].Rating = &rating
		findings[i].SubType = &sub
		findings[i].Reason = fmt.Sprintf("%s: %s", findings[i].Reason, reasonPastDepWindow)
	}
}

func capRunwayEndsGreenToPurple(vals map[string]any) {
	if vals == nil {
		return
	}
	raw, ok := vals["runway_ends"]
	if !ok {
		return
	}
	switch ends := raw.(type) {
	case []map[string]any:
		for _, end := range ends {
			if r, isStr := end["rating"].(string); isStr && r == RatingGreen {
				end["rating"] = RatingPurple
				end["sub_type"] = SubTypeIncomplete
			}
		}
	case []any:
		for _, item := range ends {
			end, isMap := item.(map[string]any)
			if !isMap {
				continue
			}
			if r, isStr := end["rating"].(string); isStr && r == RatingGreen {
				end["rating"] = RatingPurple
				end["sub_type"] = SubTypeIncomplete
			}
		}
	}
}

func seedValidityEndTimestamp(validTo *time.Time) *time.Time {
	if validTo == nil || validTo.IsZero() {
		return nil
	}
	u := validTo.UTC()
	end := time.Date(u.Year(), u.Month(), u.Day(), endOfDayHour, endOfDayMinute, endOfDaySecond, 0, time.UTC)
	return &end
}

func truncateToUTCDate(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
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

func appendSliceCopy(a, b []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(a))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

func dedupUUIDs(ids []uuid.UUID) []uuid.UUID {
	if len(ids) == 0 {
		return []uuid.UUID{}
	}
	seen := make(map[uuid.UUID]struct{}, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func deref(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

func mustUUIDv7() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}
