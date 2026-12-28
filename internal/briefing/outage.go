package briefing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// reportAnswer is what an answer holds beyond the snapshot input made from it.
type reportAnswer struct {
	fetchErr error
	// incomparable answers have reports which an input cannot hold: unreadable, skipped or of the same issue time
	incomparable bool
	// withdrawn is a NIL or CNL report, whose text an input does not hold either
	withdrawn bool
	// issuedAt is zero when the report has no issue time
	issuedAt time.Time
}

func answerOf(r StationReportInput, source string) reportAnswer {
	if source == sourceMetar {
		a := reportAnswer{fetchErr: r.MetarFetchErr, incomparable: r.MetarParseErr != nil}
		if m := r.Metar; m != nil {
			a.incomparable = len(m.SameTime)+len(m.SkippedFutureLines)+len(m.SkippedUnparseableLines) > 0
			a.withdrawn, a.issuedAt = m.IsNil || m.IsCanceled, m.IssuedAtUTC
		}
		return a
	}
	a := reportAnswer{fetchErr: r.TafFetchErr, incomparable: r.TafParseErr != nil}
	if t := r.Taf; t != nil {
		skipped := len(t.SkippedFutureLines) + len(t.SkippedUndatedLines) + len(t.SkippedUnparseableLines)
		a.incomparable = len(t.SameTime)+skipped > 0
		a.withdrawn, a.issuedAt = t.IsNil || t.IsCanceled, t.IssuedAtUTC
	}
	return a
}

// isOutageError is a closed list: any other error, also one added later, lets the run be evaluated.
func isOutageError(err error) bool {
	return errors.Is(err, weather.ErrUpstreamUnreachable) ||
		errors.Is(err, weather.ErrUpstreamStatus) ||
		errors.Is(err, weather.ErrRequestsPaused) ||
		errors.Is(err, weather.ErrRequestWait) ||
		errors.Is(err, context.DeadlineExceeded)
}

// keepsBriefing reports whether the shown briefing stays: a fetch failed with an outage error, none with another one,
// no answer is news and nothing else the briefing was made with changed. run is the evaluation of the run and in
// its input. Only the stations which the evaluation stores inputs for count.
func keepsBriefing(shown SnapshotDetail, run evaluatedFlight, in EvalInput) bool {
	if !sameBasis(shown, run, in) {
		return false
	}
	reports := make(map[string]StationReportInput)
	for _, ad := range in.Aerodromes {
		for _, r := range ad.Stations {
			reports[r.Selected.Station.ICAO] = r
		}
	}

	outage := false
	for _, input := range run.evalRes.Inputs {
		if !isStationInput(input) {
			continue
		}
		answer := answerOf(reports[*input.StationICAO], input.Source)
		switch {
		case answer.fetchErr == nil:
			before := shownInput(shown.Inputs, input)
			if isNews(answer, input, before, isBaseline(shown.InputsStatus, before)) {
				return false
			}
		case isOutageError(answer.fetchErr):
			outage = true
		default:
			return false
		}
	}
	return outage
}

func isStationInput(input SnapshotInput) bool {
	return (input.Source == sourceMetar || input.Source == sourceTaf) && input.StationICAO != nil
}

// shownInput returns the input for the same aerodrome, station and report type, or nil.
func shownInput(shown []SnapshotInput, of SnapshotInput) *SnapshotInput {
	for _, input := range shown {
		if isStationInput(input) && input.Source == of.Source && input.Subject == of.Subject &&
			*input.StationICAO == *of.StationICAO {
			return &input
		}
	}
	return nil
}

// isBaseline reports whether a different report can be called older than the input: it is current and the briefing
// lists no gap for its station and report type. A report from the future, with unconfirmed dates, next to skipped
// ones or short of the flight window is listed there.
func isBaseline(status InputsStatus, input *SnapshotInput) bool {
	return input != nil && input.Status == InputStatusOK &&
		!slices.ContainsFunc(status.MissingInputs, func(m InputsStatusMissingItem) bool {
			return m.Subject == *input.StationICAO && m.Source == input.Source
		})
}

// isNews reports whether an answer says more than the shown input. What cannot be compared is news. current is the
// input which the run would store for the answer, and baseline is what isBaseline says of the shown one.
func isNews(answer reportAnswer, current SnapshotInput, shown *SnapshotInput, baseline bool) bool {
	if shown == nil || shown.Status == InputStatusFailed || answer.incomparable {
		return true
	}
	if current.Payload == nil && !answer.withdrawn {
		// an empty answer
		return shown.Payload != nil && (!baseline || !current.FetchedAt.Before(shown.FetchedAt))
	}
	if !answer.withdrawn && shown.Payload != nil && *shown.Payload == *current.Payload {
		return false
	}
	older := baseline && !answer.issuedAt.IsZero() && shown.IssuedAt != nil && answer.issuedAt.Before(*shown.IssuedAt)
	return !older
}

// sameBasis reports whether a run was evaluated from what the shown briefing was made with, apart from the weather.
func sameBasis(shown SnapshotDetail, run evaluatedFlight, in EvalInput) bool {
	// as JSON, because the stored values were read from it
	before, beforeErr := json.Marshal(shown.FlightParams)
	after, afterErr := json.Marshal(run.flightParams)
	if beforeErr != nil || afterErr != nil || !bytes.Equal(before, after) {
		return false
	}
	current := SnapshotDetail{
		Computed:     run.evalRes.Computed,
		Inputs:       run.evalRes.Inputs,
		References:   run.evalRes.References,
		NotChecked:   run.evalRes.NotChecked,
		InputsStatus: run.evalRes.InputsStatus,
	}
	return slices.Equal(basisOf(shown), basisOf(current)) && sameMetarRoles(shown, in)
}

// basisOf lists the stations, reference data, profiles and rules of a briefing, what it left out and whether the
// departure window had ended.
func basisOf(briefing SnapshotDetail) []string {
	var out []string
	for _, key := range []string{
		"flight_kind", "rules_jurisdiction", "rules_version", "seed_valid_from", "seed_valid_to",
	} {
		out = append(out, fmt.Sprint(key, " ", briefing.Computed[key]))
	}
	for _, ref := range briefing.References {
		id := uuid.Nil
		if ref.RefID != nil {
			id = *ref.RefID
		}
		out = append(out, fmt.Sprint(ref.Kind, " ", id, " ", ref.Label, " ", ref.Hash, " ", ref.Unverified))
	}
	stations := make(map[string]bool)
	for _, input := range briefing.Inputs {
		if isStationInput(input) {
			stations[*input.StationICAO+" "+input.Source] = true
			category := ""
			if input.StationCategory != nil {
				category = *input.StationCategory
			}
			out = append(
				out,
				fmt.Sprint("input ", input.Subject, " ", *input.StationICAO, " ", input.Source, " ", category),
			)
		}
	}
	// a gap without an input comes from the flight, the pins or the reference data, not from a report
	for _, missing := range briefing.InputsStatus.MissingInputs {
		if !stations[missing.Subject+" "+missing.Source] {
			out = append(out, fmt.Sprint("missing ", missing.Subject, " ", missing.Source, " ", missing.Status))
		}
	}
	if slices.ContainsFunc(briefing.NotChecked, func(n NotCheckedItem) bool { return n.Item == reasonPastDepWindow }) {
		out = append(out, reasonPastDepWindow)
	}
	slices.Sort(out)
	return out
}

// sameMetarRoles reports whether the METAR of each aerodrome counts now as it did when the shown briefing was
// evaluated. Its time is stored without the fraction of a second, which is safe as a role only moves one way.
func sameMetarRoles(shown SnapshotDetail, in EvalInput) bool {
	evaluated, ok := shown.Computed["evaluated_at"].(string)
	at, err := time.Parse(time.RFC3339, evaluated)
	if !ok || err != nil {
		return false
	}
	then := in
	then.NowUTC = at
	for _, ad := range in.Aerodromes {
		// as in Evaluate, which rates no METAR of these
		if ad.SameAsDestination || ad.OutOfSeed || ad.NoArrivalTime {
			continue
		}
		modeThen, requiredThen := resolveMetarMode(ad, then)
		modeNow, requiredNow := resolveMetarMode(ad, in)
		if modeThen != modeNow || requiredThen != requiredNow {
			return false
		}
	}
	return true
}
