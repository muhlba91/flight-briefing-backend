package briefing_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// outcome is what the requests for one station give in a run.
type outcome struct {
	name  string
	raw   answers
	fails failure
	// isNews marks an answer which always counts as news, so that the same one again writes a briefing
	isNews bool
}

// outcomes are answers with and without a usable report, and failures.
func outcomes(icao string) []outcome {
	metar, taf := metarAnswers(icao), tafAnswers(icao)
	clearAnswers := answers{metar: metar["clear"], taf: taf["clear"]}
	red := answers{metar: metar["red"], taf: taf["red"]}
	later := answers{metar: "METAR " + icao + " 260910Z 31006KT 9999 FEW045 04/M02 Q1022", taf: taf["clear"]}
	return []outcome{
		{name: "clear", raw: clearAnswers},
		{name: "red", raw: red},
		{name: "later METAR", raw: later},
		{name: "empty"},
		{name: "NIL with tail", raw: answers{metar: metar["NIL with tail"], taf: taf["clear"]}, isNews: true},
		{name: "garbled TAF", raw: answers{metar: metar["clear"], taf: taf["garbled only"]}, isNews: true},
		{name: "METAR fails", raw: later, fails: failure{metar: true}},
		{name: "TAF fails", raw: later, fails: failure{taf: true}},
		{name: "both fail", raw: clearAnswers, fails: failure{metar: true, taf: true}},
	}
}

// stationOutcome is one station of an aerodrome with what it gives in a run.
func stationOutcome(
	t *testing.T,
	icao, category string,
	distance float64,
	o outcome,
	now time.Time,
) briefing.StationReportInput {
	t.Helper()
	rep := briefing.StationReportInput{Selected: weather.SelectedStation{
		Station: validityStation(icao), Category: category, DistanceNM: distance, BearingDeg: 90,
	}}
	result := func(kind, raw string) weather.FetchResult {
		status := weather.FetchStatusOK
		if raw == "" {
			status = weather.FetchStatusEmpty
		}
		return weather.FetchResult{StationICAO: icao, Kind: kind, Status: status, RawText: raw, FetchedAt: now}
	}
	errOf := func(fails bool) error {
		if fails {
			return weather.ErrUpstreamUnreachable
		}
		return nil
	}
	briefing.ReportsForTest(&rep, result(metarKind, o.raw.metar), errOf(o.fails.metar),
		result(tafKind, o.raw.taf), errOf(o.fails.taf), now)
	return rep
}

// flightRun is the input of one run, of a quick check with two stations or of a route whose aerodromes share them.
func flightRun(t *testing.T, route bool, now, etd time.Time, first, second outcome) briefing.EvalInput {
	t.Helper()
	own := func() briefing.StationReportInput {
		return stationOutcome(t, ownICAO, weather.StationCategoryOwn, 0, first, now)
	}
	reference := func() briefing.StationReportInput {
		return stationOutcome(t, otherICAO, weather.StationCategoryReference, 10, second, now)
	}
	in := quickCheckAt(t, now, etd, own(), reference())
	if route {
		departure := in.Aerodromes[0]
		departure.Role = briefing.RoleDeparture
		destination := departure
		destination.Role, destination.Stations = briefing.RoleDestination, []briefing.StationReportInput{reference()}
		destination.TargetTime = etd.Add(time.Hour)
		destination.WindowStart, destination.WindowEnd = etd, etd.Add(2*time.Hour)
		destination.CoreStart, destination.CoreEnd = destination.WindowStart, destination.WindowEnd
		in.FlightKind, in.Aerodromes = briefing.FlightKindRoute, []briefing.AerodromeEvalInput{departure, destination}
	}
	return in
}

// requireSound checks what every briefing of a sequence of runs has to hold.
func requireSound(t *testing.T, s briefing.SnapshotDetail, now time.Time, unheld briefing.SnapshotDetail, msg string) {
	t.Helper()

	var ids []uuid.UUID
	rows := map[string]bool{}
	reported := map[string]bool{}
	for _, input := range s.Inputs {
		ids = append(ids, input.ID)
		payload := ""
		if input.Payload != nil {
			payload = *input.Payload
		}
		row := fmt.Sprint(input.Subject, *input.SubjectRole, *input.StationICAO, input.Source, input.Status, payload)
		assert.False(t, rows[row], "%s: listed twice: %s", msg, row)
		rows[row] = true
		if input.CarriedOver {
			assert.Equal(t, briefing.InputStatusOK, input.Status, "%s: carried %s", msg, row)
			assert.NotEmpty(t, payload, "%s: carried %s", msg, row)
			reported[*input.StationICAO+" "+strings.ToUpper(input.Source)] = true
		}
	}
	for _, part := range strings.Split(s.InputsStatus.Summary, "; ") {
		if name, ok := strings.CutSuffix(part, " not fetched, earlier report used"); ok {
			assert.True(t, reported[name], "%s: %s", msg, part)
		}
	}
	for i, f := range s.Findings {
		for _, id := range f.InputIDs {
			assert.Contains(t, ids, id, "%s: input of %s", msg, f.Reason)
		}
		if f.Kind != briefing.KindCheck || *f.CheckCode == rules.CheckDaylight {
			continue
		}
		// one which rates worse than the run alone does is held, which ends with its deadline
		at := slices.IndexFunc(unheld.Findings, func(u briefing.Finding) bool {
			return u.Kind == f.Kind && *u.CheckCode == *f.CheckCode && *u.SubjectRole == *f.SubjectRole
		})
		require.GreaterOrEqual(t, at, 0)
		alone, _ := tier(*unheld.Findings[at].Rating, subTypeOf(unheld.Findings[at].SubType),
			unheld.Findings[at].ExceedsRed)
		rank, name := tier(*f.Rating, subTypeOf(f.SubType), f.ExceedsRed)
		if rank > alone {
			if assert.NotNil(t, s.Findings[i].StaleAt, "%s: %s held %s without an end", msg, *f.CheckCode, name) {
				assert.True(t, now.Before(*f.StaleAt), "%s: %s held %s past %s", msg, *f.CheckCode, name, f.StaleAt)
			}
		}
	}
}

// ratings are what a briefing rates, without what differs from run to run.
func ratings(s briefing.SnapshotDetail) []string {
	out := []string{fmt.Sprint(s.Overall.Rating, subTypeOf(s.Overall.SubType))}
	for _, f := range s.Findings {
		if f.Kind == briefing.KindCheck {
			out = append(out, fmt.Sprint(*f.SubjectRole, *f.CheckCode, *f.Rating, subTypeOf(f.SubType),
				f.ExceedsRed, f.StaleAt, f.Reason))
		}
	}
	return out
}

// sequences of runs with mixed failures and recoveries leave every briefing sound.
func TestHeldRating_SequencesOfRuns(t *testing.T) {
	t.Parallel()

	const sequences = 400
	// a fixed seed, so that a failing sequence fails again
	random := rand.New(rand.NewPCG(1, 2))
	for n := range sequences {
		route := n%2 == 1
		etd := []time.Time{atClock(10, 30), atClock(12, 0), atClock(14, 0)}[random.IntN(3)]
		now := atClock(9, 15)
		var shown briefing.SnapshotDetail
		var trace []string
		for range 4 + random.IntN(3) {
			first := outcomes(ownICAO)[random.IntN(len(outcomes(ownICAO)))]
			second := outcomes(otherICAO)[random.IntN(len(outcomes(otherICAO)))]
			trace = append(trace, fmt.Sprintf("%s %s/%s", now.Format("15:04"), first.name, second.name))
			msg := fmt.Sprintf("sequence %d, route %t, ETD %s, %s", n, route, etd.Format("15:04"),
				strings.Join(trace, ", "))
			in := flightRun(t, route, now, etd, first, second)
			after, err := briefing.CarriedRunForTest(shown, in)
			require.NoError(t, err)
			alone := shown
			alone.Findings = nil
			unheld, err := briefing.CarriedRunForTest(alone, in)
			require.NoError(t, err)
			requireSound(t, after, now, unheld, msg)

			// the same answers again keep the briefing, while a request fails
			if (first.fails != (failure{}) || second.fails != (failure{})) && !first.isNews && !second.isNews {
				keeps, keepErr := briefing.KeepsShownForTest(after, in)
				require.NoError(t, keepErr)
				assert.True(t, keeps, "%s: the same answers wrote a new briefing", msg)
			}
			shown = after
			now = now.Add(time.Duration(5+random.IntN(40)) * time.Minute)
			if t.Failed() {
				return
			}
		}
		// fresh answers rate as in a first run
		in := flightRun(t, route, now, etd, outcomes(ownICAO)[0], outcomes(otherICAO)[0])
		recovered, err := briefing.CarriedRunForTest(shown, in)
		require.NoError(t, err)
		first, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{}, in)
		require.NoError(t, err)
		require.Equal(t, ratings(first), ratings(recovered), "sequence %d: %s", n, strings.Join(trace, ", "))
	}
}
