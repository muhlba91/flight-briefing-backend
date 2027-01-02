package briefing

import (
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// holdEarlier applies the rule of a failed request: no weather check which depended on the station rates better than
// on the shown briefing, or ends later, until that rating would have expired. Where the run rates a check or a runway
// end better, the earlier one stands. It returns the inputs with those which an earlier one rests on.
func holdEarlier(in EvalInput, findings []Finding, inputs []SnapshotInput) []SnapshotInput {
	if in.Shown == nil {
		return inputs
	}
	failed := failedRequests(in)
	for i := range findings {
		f := &findings[i]
		if f.Kind != KindCheck || *f.CheckCode == rules.CheckDaylight {
			continue
		}
		at := slices.IndexFunc(in.Shown.Findings, func(e Finding) bool {
			return e.Kind == KindCheck && *e.CheckCode == *f.CheckCode && e.Subject == f.Subject &&
				deref(e.SubjectRole) == deref(f.SubjectRole)
		})
		if at < 0 {
			continue
		}
		earlier := in.Shown.Findings[at]
		end := heldUntil(in, earlier)
		if !dependsOnFailed(in.Shown, earlier, failed) {
			continue
		}
		if !in.NowUTC.Before(end) {
			// an unknown one keeps its end over further failures, so that it does not start again
			if *earlier.Rating == RatingUnknown && *f.Rating == RatingUnknown {
				f.StaleAt = &end
			}
			continue
		}
		inputs = hold(in.Shown, f, earlier, end, inputs, failed)
	}
	return inputs
}

// heldUntil is the time until which an earlier finding holds: its end. One without an end, as an unknown one, holds
// for as long as a METAR lasts, counted from its evaluation.
func heldUntil(in EvalInput, earlier Finding) time.Time {
	if earlier.StaleAt != nil {
		return *earlier.StaleAt
	}
	text, _ := in.Shown.Computed["evaluated_at"].(string)
	// without the time of the evaluation it has ended
	evaluated, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}
	}
	return evaluated.Add(time.Duration(in.Rules.MetarStaleAfterMin()) * time.Minute)
}

// hold keeps the worse of a finding of the run and its earlier one, with the worse end of each runway and the earlier
// deadline.
func hold(
	shown *SnapshotDetail,
	f *Finding,
	earlier Finding,
	end time.Time,
	inputs []SnapshotInput,
	failed map[string]bool,
) []SnapshotInput {
	rank := findingRank(*f)
	better := rank < findingRank(earlier)
	var own []uuid.UUID
	takesEarlier := better
	if better {
		values, _ := worstEnds(earlier.Values, f.Values)
		*f = earlier
		f.ID, f.Values, f.StaleAt = mustUUIDv7(), values, &end
	} else {
		own = f.InputIDs
		f.Values, takesEarlier = worstEnds(f.Values, earlier.Values)
		// an unknown one takes no end from a rating which it is worse than
		if rank != dirRankUnknown || *earlier.Rating == RatingUnknown {
			f.StaleAt = minTimePtr(f.StaleAt, &end)
		}
	}
	if takesEarlier {
		var ids []uuid.UUID
		ids, inputs = listInputs(shown, earlier.InputIDs, inputs, failed)
		f.InputIDs = dedupUUIDs(appendSliceCopy(own, ids))
	}
	return inputs
}

// failedRequests are the report types of each station whose request failed in an outage, by "station source".
func failedRequests(in EvalInput) map[string]bool {
	failed := map[string]bool{}
	for _, ad := range in.Aerodromes {
		for _, r := range ad.Stations {
			station := r.Selected.Station.ICAO
			if r.MetarCarried || isOutageError(r.MetarFetchErr) {
				failed[station+" "+sourceMetar] = true
			}
			if r.TafCarried || isOutageError(r.TafFetchErr) ||
				r.Replaced != nil && (r.Replaced.Carried || isOutageError(r.Replaced.FetchErr)) {
				failed[station+" "+sourceTaf] = true
			}
		}
	}
	return failed
}

// dependsOnFailed reports whether an earlier finding depended on a station with a failed request: it rests on a report
// of it, or the station had no usable or only a carried report for the aerodrome.
func dependsOnFailed(shown *SnapshotDetail, earlier Finding, failed map[string]bool) bool {
	return slices.ContainsFunc(shown.Inputs, func(input SnapshotInput) bool {
		return isWeatherInput(input) && deref(input.SubjectRole) == deref(earlier.SubjectRole) &&
			(failed[*input.StationICAO+" "+sourceMetar] || failed[*input.StationICAO+" "+sourceTaf]) &&
			(input.Status != InputStatusOK || input.CarriedOver || slices.Contains(earlier.InputIDs, input.ID))
	})
}

// listInputs returns the ids under which the reports of an earlier finding are listed in the run, and the inputs of
// the run with those which it does not list yet. A gap of the earlier briefing is no report and is not listed again.
func listInputs(
	shown *SnapshotDetail,
	earlier []uuid.UUID,
	inputs []SnapshotInput,
	failed map[string]bool,
) ([]uuid.UUID, []SnapshotInput) {
	ids := make([]uuid.UUID, 0, len(earlier))
	for _, input := range shown.Inputs {
		if !isWeatherInput(input) || !holdsReport(input) || !slices.Contains(earlier, input.ID) {
			continue
		}
		at := slices.IndexFunc(inputs, func(listed SnapshotInput) bool {
			return isWeatherInput(listed) && holdsReport(listed) && listed.Source == input.Source &&
				listed.Subject == input.Subject && deref(listed.SubjectRole) == deref(input.SubjectRole) &&
				*listed.StationICAO == *input.StationICAO && *listed.Payload == *input.Payload
		})
		if at >= 0 {
			ids = append(ids, inputs[at].ID)
			continue
		}
		input.ID, input.Held = mustUUIDv7(), true
		input.CarriedOver = failed[*input.StationICAO+" "+input.Source]
		inputs = append(inputs, input)
		ids = append(ids, input.ID)
	}
	return ids, inputs
}

func findingRank(f Finding) int {
	rank, _, _ := directionRank(deref(f.Rating), f.SubType, f.ExceedsRed)
	return rank
}

// worstEnds returns the values with each runway end which other rates worse taken from there, and whether one was.
func worstEnds(values, other map[string]any) (map[string]any, bool) {
	ends, others := runwayEnds(values), runwayEnds(other)
	taken := false
	for i, end := range ends {
		for _, o := range others {
			if o["designator"] == end["designator"] && endRank(o) > endRank(end) {
				ends[i], taken = o, true
			}
		}
	}
	if !taken {
		return values, false
	}
	out := maps.Clone(values)
	out[valKeyRunwayEnds] = ends
	return out, true
}

// runwayEnds copies the list of runway ends, also of values which were stored and read again.
func runwayEnds(values map[string]any) []map[string]any {
	switch ends := values[valKeyRunwayEnds].(type) {
	case []map[string]any:
		return slices.Clone(ends)
	case []any:
		out := make([]map[string]any, 0, len(ends))
		for _, item := range ends {
			if end, ok := item.(map[string]any); ok {
				out = append(out, end)
			}
		}
		return out
	}
	return nil
}

func endRank(end map[string]any) int {
	rating, _ := end["rating"].(string)
	subType, _ := end["sub_type"].(string)
	exceedsRed, _ := end["exceeds_red"].(bool)
	rank, _, _ := directionRank(rating, &subType, exceedsRed)
	return rank
}
