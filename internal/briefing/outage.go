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

func answerOf(r StationReportInput, input SnapshotInput) reportAnswer {
	if input.replaced {
		return tafAnswer(r.Replaced.FetchErr, r.Replaced.ParseErr, r.Replaced.Taf)
	}
	if input.Source == sourceMetar {
		a := reportAnswer{fetchErr: r.MetarFetchErr, incomparable: r.MetarParseErr != nil}
		if m := r.Metar; m != nil {
			a.incomparable = len(m.SameTime)+len(m.SkippedFutureLines)+len(m.SkippedUnparseableLines) > 0
			a.withdrawn, a.issuedAt = m.IsNil || m.IsCanceled, m.IssuedAtUTC
		}
		return a
	}
	return tafAnswer(r.TafFetchErr, r.TafParseErr, r.Taf)
}

func tafAnswer(fetchErr, parseErr error, t *weather.Taf) reportAnswer {
	a := reportAnswer{fetchErr: fetchErr, incomparable: parseErr != nil}
	if t != nil {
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
// no answer is news and nothing else the briefing was made with changed. A departure which is now within the refresh
// window is no change. run is the evaluation of the run and in its input. Only the stations which the evaluation stores
// inputs for count.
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
		// only a failed request of this run carries a report
		if input.CarriedOver {
			outage = true
			continue
		}
		answer := answerOf(reports[*input.StationICAO], input)
		switch {
		case answer.fetchErr == nil:
			before := shownInput(shown.Inputs, input)
			if isNews(answer, input, before, isBaseline(shown, before, in)) {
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

func isWeatherInput(input SnapshotInput) bool {
	return (input.Source == sourceMetar || input.Source == sourceTaf) && input.StationICAO != nil
}

func isStationInput(input SnapshotInput) bool {
	// a held one is the report of an earlier run, no answer of this one
	return !input.Held && isWeatherInput(input)
}

// shownInput returns the input for the same aerodrome, role, station and report type, or nil. A round trip has one
// aerodrome in two roles. A station can have two TAFs: the one with the same validity start is taken, else the older
// one for the answer of the replaced TAF and the newer one for the other answer.
func shownInput(shown []SnapshotInput, of SnapshotInput) *SnapshotInput {
	var found *SnapshotInput
	for _, input := range shown {
		if !sameReport(input, of) {
			continue
		}
		if of.ValidFrom != nil && input.ValidFrom != nil && input.ValidFrom.Equal(*of.ValidFrom) {
			return &input
		}
		if found == nil || validFromOf(input).Before(validFromOf(*found)) == of.replaced {
			found = &input
		}
	}
	return found
}

// validFromOf is zero for an input without a validity.
func validFromOf(input SnapshotInput) time.Time {
	if input.ValidFrom == nil {
		return time.Time{}
	}
	return *input.ValidFrom
}

// sameReport reports whether two inputs hold a report of one type and station for the same aerodrome and role.
func sameReport(input, of SnapshotInput) bool {
	return isStationInput(input) && input.Source == of.Source && input.Subject == of.Subject &&
		deref(input.SubjectRole) == deref(of.SubjectRole) && *input.StationICAO == *of.StationICAO
}

// isBaseline reports whether a different report can be called older than the input: it is current, the briefing
// lists no gap for its station and report type, all of it could be read and the TAFs of the station cover the window
// of its aerodrome together. A report from the future, with unconfirmed dates or next to skipped ones is listed as a
// gap. A TAF short of the window is not, when the one of another station covers it.
func isBaseline(shown SnapshotDetail, input *SnapshotInput, run EvalInput) bool {
	if input == nil || input.Status != InputStatusOK || input.CarriedOver {
		return false
	}
	missing := slices.ContainsFunc(shown.InputsStatus.MissingInputs, func(m InputsStatusMissingItem) bool {
		return m.Subject == *input.StationICAO && m.Source == input.Source
	})
	return !missing && readInFull(input) &&
		(input.Source != sourceTaf || coversWindowOf(shown.Inputs, *input, run))
}

// readInFull reports whether the report of an input has no unrecognized group and leaves out no value which the
// checks rate. It reads the stored text again, as the briefing does not list every unreadable value.
func readInFull(input *SnapshotInput) bool {
	if input.Payload == nil {
		return false
	}
	if input.Source == sourceMetar {
		m, err := weather.ParseMetar(*input.Payload, input.FetchedAt)
		return err == nil && len(m.UnrecognizedTokens) == 0 && m.SpreadC != nil && isComplete(m.Elements) &&
			!slices.ContainsFunc(m.Trends, func(t weather.MetarTrend) bool {
				return !isReadable(t.Elements) || weather.FogWithoutVisibility(t.Elements, t.HasVisibility)
			})
	}
	t, err := weather.ParseTaf(*input.Payload, input.FetchedAt)
	return err == nil && len(t.UnrecognizedTokens) == 0 && !t.HasCorruptGroup && !t.HasOutOfValidityGroup &&
		!slices.ContainsFunc(t.Groups, func(g weather.TafGroup) bool {
			// these replace the forecast before them, the other groups give only what changes
			whole := g.Kind == weather.GroupKindBase || g.Kind == weather.GroupKindFM
			if whole {
				return !isComplete(g.Elements)
			}
			return !isReadable(g.Elements) || weather.FogWithoutVisibility(g.Elements, g.HasVisibility)
		})
}

// isReadable reports whether no value which the elements give is reported with slashes. A wind must have a
// direction and a speed.
func isReadable(e weather.Elements) bool {
	wind := e.Wind == nil || e.Wind.SpeedKt != nil && !e.Wind.DirectionUnknown
	return wind && !e.VisibilityUnknown && !e.CeilingUnknown && !e.WeatherUnknown
}

// isComplete reports whether readable elements also give wind, visibility and sky.
func isComplete(e weather.Elements) bool {
	return isReadable(e) && e.Wind != nil && e.VisibilityM != nil && (e.CAVOK || e.ClearClouds || len(e.Clouds) > 0)
}

// coversWindowOf reports whether the TAFs of the station of an input are valid together for the window of its
// aerodrome, from the time on which the run needs it.
func coversWindowOf(shown []SnapshotInput, of SnapshotInput, run EvalInput) bool {
	var tafs []*weather.Taf
	for _, input := range shown {
		if sameReport(input, of) && input.Status == InputStatusOK && input.ValidFrom != nil && input.ValidTo != nil {
			tafs = append(tafs, &weather.Taf{ValidFromUTC: *input.ValidFrom, ValidToUTC: *input.ValidTo})
		}
	}
	return slices.ContainsFunc(run.Aerodromes, func(ad AerodromeEvalInput) bool {
		return ad.Role == deref(of.SubjectRole) && ad.Aerodrome.ICAO == of.Subject &&
			coverTogether(tafs, coverageStart(ad.WindowStart, ad.WindowEnd, run.NowUTC), ad.WindowEnd)
	})
}

// isNews reports whether an answer says more than the shown input. What cannot be compared is news. current is the
// input which the run would store for the answer, and baseline is what isBaseline says of the shown one.
func isNews(answer reportAnswer, current SnapshotInput, shown *SnapshotInput, baseline bool) bool {
	// an answer which confirms a carried report is news, as the briefing does not count it as checked
	if shown == nil || shown.Status == InputStatusFailed || answer.incomparable ||
		shown.CarriedOver && current.Payload != nil {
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
			out = append(out, fmt.Sprint("input ", input.Subject, " ", deref(input.SubjectRole), " ",
				*input.StationICAO, " ", input.Source, " ", category))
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
	// the second TAF of a station, which only a handover has, changes nothing of the basis
	return slices.Compact(out)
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
		// a departure which crossed into the refresh window keeps the briefing, so that a failed request is never
		// taken for a check
		if (ad.Role == RoleQuickCheck || ad.Role == RoleDeparture) && modeNow == metarModePrimary {
			continue
		}
		if modeThen != modeNow || requiredThen != requiredNow {
			return false
		}
	}
	return true
}
