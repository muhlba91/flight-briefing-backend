package briefing_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// nilTail is an answer without a usable report which bars green, so that nothing of it can be carried.
const (
	nilTail   = "METAR LZZ1 260900Z NIL TSRA"
	latestTaf = "TAF LZZ1 260945Z 2609/2618 27010KT 9999 SCT045"
)

// the departure at 12:00 has its refresh window from 10:00, which ends the ratings of the runs before.
func TestHeldRating_EndsWithTheEarlierOne(t *testing.T) {
	t.Parallel()

	stations := map[string]answers{ownICAO: {
		metar: metarAnswers(ownICAO)["NIL with tail"], taf: tafAnswers(ownICAO)["clear"],
	}}
	first, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{},
		differentialRun(t, atClock(9, 15), atClock(12, 0), stations, "", failure{}))
	require.NoError(t, err)
	shown := first
	for _, step := range []struct {
		hour, minute int
		held         bool
	}{{9, 35, true}, {9, 59, true}, {10, 0, false}} {
		in := differentialRun(t, atClock(step.hour, step.minute), atClock(12, 0), stations, ownICAO,
			failure{metar: true})
		shown, err = briefing.CarriedRunForTest(shown, in)
		require.NoError(t, err)
		was := findCheck(t, first.Findings, "LZA1", rules.CheckThunderstorm)
		is := findCheck(t, shown.Findings, "LZA1", rules.CheckThunderstorm)
		assert.Equal(t, step.held, was.Reason == is.Reason, "%02d:%02d %s", step.hour, step.minute, is.Reason)
		if step.held {
			assert.Equal(t, was.Rating, is.Rating)
			assert.Equal(t, was.StaleAt, is.StaleAt)
		}
	}
}

// only the aerodrome whose station fails keeps its rating, also in the aerodrome and overall ratings of a route.
func TestHeldRating_OfARouteAerodrome(t *testing.T) {
	t.Parallel()

	run := func(shown briefing.SnapshotDetail, metar string, err error) briefing.SnapshotDetail {
		in := routeInput(t, windGreen, windGreen, windGreen)
		rep := briefing.StationReportInput{Selected: in.Aerodromes[0].Stations[0].Selected}
		answer := func(raw string) weather.FetchResult {
			return weather.FetchResult{
				StationICAO: "LZX1", Status: weather.FetchStatusOK, RawText: raw, FetchedAt: in.NowUTC,
			}
		}
		briefing.ReportsForTest(&rep, answer(metar), err,
			answer("TAF LZX1 260800Z 2609/2618 "+windGreen+" CAVOK"), err, in.NowUTC)
		// a second station keeps the checks rated when both requests of the first one fail
		other := makeStationReport(t,
			weather.Station{ICAO: "LZX4", ElevationFt: 1000, Reports: []string{"metar", "taf"}},
			weather.StationCategoryReference, 10, 90, 0, in.NowUTC,
			"METAR LZX4 260900Z "+windGreen+" CAVOK 04/M02 Q1022", "TAF LZX4 260800Z 2609/2618 "+windGreen+" CAVOK")
		in.Aerodromes[0].Stations = []briefing.StationReportInput{rep, other}
		out, err := briefing.CarriedRunForTest(shown, in)
		require.NoError(t, err)
		return out
	}
	before := run(briefing.SnapshotDetail{}, "METAR LZX1 260900Z NIL TSRA", nil)
	require.Equal(t, briefing.RatingPurple, before.Overall.Rating)

	after := run(before, "", weather.ErrUpstreamUnreachable)

	assert.Equal(t, before.Overall, after.Overall)
	assert.Equal(t, before.Aerodromes, after.Aerodromes)
	assert.Equal(t, before.Deciding, after.Deciding)
	assert.Equal(t, briefing.RatingGreen,
		*findRoleCheck(t, after.Findings, briefing.RoleDestination, rules.CheckThunderstorm).Rating)
}

func findRoleCheck(t *testing.T, findings []briefing.Finding, role, code string) briefing.Finding {
	t.Helper()
	for _, f := range findings {
		if f.Kind == briefing.KindCheck && *f.SubjectRole == role && *f.CheckCode == code {
			return f
		}
	}
	t.Fatalf("no check %s of the %s", code, role)
	return briefing.Finding{}
}

// the stored briefing lists the input which a held rating rests on, over consecutive failures.
func TestJobWorker_HoldsARatingWhileTheRequestFails(t *testing.T) {
	c := newCarryEnv(t, time.Hour)
	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, nil, map[string]string{
		"metar:LZZ1": nilTail, "taf:LZZ1": newerTaf,
	})
	before := findCheck(t, c.detail().LatestSnapshot.Findings, "LZZ1", rules.CheckThunderstorm)
	require.NotEqual(t, briefing.RatingGreen, *before.Rating)

	for i, at := range []time.Time{atClock(9, 45), atClock(9, 55)} {
		c.refresh(at, briefing.JobStateSucceeded, []string{"metar:LZZ1"},
			map[string]string{"taf:LZZ1": []string{laterTaf, latestTaf}[i]})
		snapshot := *c.detail().LatestSnapshot
		held := findCheck(t, snapshot.Findings, "LZZ1", rules.CheckThunderstorm)
		assert.Equal(t, before.Rating, held.Rating)
		assert.Equal(t, before.Reason, held.Reason)
		assert.Equal(t, before.StaleAt, held.StaleAt)
		var listed []uuid.UUID
		for _, input := range snapshot.Inputs {
			listed = append(listed, input.ID)
		}
		assert.Subset(t, listed, held.InputIDs)
	}
}

// a runway end which the earlier briefing rated worse stays so, also where the check itself rates no better.
func TestHeldRating_KeepsTheWorseRunwayEnd(t *testing.T) {
	t.Parallel()

	stations := map[string]answers{ownICAO: {
		metar: metarAnswers(ownICAO)["clear"], taf: tafAnswers(ownICAO)["clear"],
	}}
	first, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{},
		differentialRun(t, atClock(9, 15), atClock(10, 30), stations, "", failure{}))
	require.NoError(t, err)
	end := func(s briefing.SnapshotDetail) map[string]any {
		ends, ok := findCheck(t, s.Findings, ownICAO, rules.CheckCrosswind).Values["runway_ends"].([]any)
		require.True(t, ok)
		out, ok := ends[0].(map[string]any)
		require.True(t, ok)
		return out
	}
	end(first)["rating"] = briefing.RatingRed

	after, err := briefing.CarriedRunForTest(first,
		differentialRun(t, atClock(9, 35), atClock(10, 30), stations, ownICAO, failure{metar: true}))

	require.NoError(t, err)
	assert.Equal(t, briefing.RatingRed, end(after)["rating"])
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, after.Findings, ownICAO, rules.CheckCrosswind).Rating)
}

// one without an end is held for as long as a METAR lasts, counted from the run which rated it.
func TestHeldRating_WithoutAnEndIsBounded(t *testing.T) {
	t.Parallel()

	silent := answers{}
	clearAnswers := func(icao string) answers {
		return answers{metar: metarAnswers(icao)["clear"], taf: tafAnswers(icao)["clear"]}
	}
	shown, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{}, differentialRun(t, atClock(9, 15),
		atClock(10, 30), map[string]answers{ownICAO: silent, otherICAO: silent}, "", failure{}))
	require.NoError(t, err)
	require.Nil(t, findCheck(t, shown.Findings, ownICAO, rules.CheckThunderstorm).StaleAt)
	stations := map[string]answers{ownICAO: silent, otherICAO: clearAnswers(otherICAO)}
	for _, step := range []struct {
		hour, minute int
		held         bool
	}{{9, 35, true}, {10, 44, true}, {10, 45, false}} {
		shown, err = briefing.CarriedRunForTest(shown, differentialRun(t, atClock(step.hour, step.minute),
			atClock(10, 30), stations, ownICAO, failure{metar: true, taf: true}))
		require.NoError(t, err)
		rating := *findCheck(t, shown.Findings, ownICAO, rules.CheckThunderstorm).Rating
		assert.Equal(t, step.held, rating == briefing.RatingUnknown, "%02d:%02d %s", step.hour, step.minute, rating)
	}
}

// the input of a held rating is listed once, and does not count as a report of the next run.
func TestHeldRating_ListsItsInputOnce(t *testing.T) {
	t.Parallel()

	stations := map[string]answers{ownICAO: {
		metar: metarAnswers(ownICAO)["red"], taf: tafAnswers(ownICAO)["clear"],
	}}
	first, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{},
		differentialRun(t, atClock(9, 15), atClock(10, 30), stations, "", failure{}))
	require.NoError(t, err)
	stations[ownICAO] = answers{
		metar: "METAR LZA1 260930Z 31006KT 9999 FEW045 04/M02 Q1022", taf: tafAnswers(ownICAO)["clear"],
	}
	in := differentialRun(t, atClock(9, 35), atClock(10, 30), stations, ownICAO, failure{taf: true})

	second, err := briefing.CarriedRunForTest(first, in)

	require.NoError(t, err)
	var metars []string
	for _, input := range second.Inputs {
		if input.Source == metarKind {
			metars = append(metars, *input.Payload)
		}
	}
	assert.Len(t, metars, 2)
	keeps, err := briefing.KeepsShownForTest(second, in)
	require.NoError(t, err)
	assert.True(t, keeps)

	// nor is it carried when the request for the newer one fails
	third, err := briefing.CarriedRunForTest(second,
		differentialRun(t, atClock(9, 40), atClock(10, 30), stations, ownICAO, failure{metar: true}))
	require.NoError(t, err)
	for _, input := range third.Inputs {
		if input.Source == metarKind && input.CarriedOver && !input.Held {
			assert.Contains(t, *input.Payload, "260930Z")
		}
	}
}

// a gap of the earlier briefing is no report which could be used again.
func TestHeldRating_ListsNoGapAsAnEarlierReport(t *testing.T) {
	t.Parallel()

	stations := map[string]answers{ownICAO: {}, otherICAO: {}}
	first, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{},
		differentialRun(t, atClock(9, 15), atClock(10, 30), stations, "", failure{}))
	require.NoError(t, err)
	stations[otherICAO] = answers{
		metar: metarAnswers(otherICAO)["clear"], taf: tafAnswers(otherICAO)["clear"],
	}

	second, err := briefing.CarriedRunForTest(first,
		differentialRun(t, atClock(9, 35), atClock(10, 30), stations, ownICAO, failure{metar: true, taf: true}))

	require.NoError(t, err)
	assert.NotContains(t, second.InputsStatus.Summary, "earlier report used")
}

// an unknown one keeps the end it was given over further failures, also past it.
func TestHeldRating_AnUnknownOneKeepsItsEnd(t *testing.T) {
	t.Parallel()

	stations := map[string]answers{ownICAO: {}, otherICAO: {}}
	shown, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{},
		differentialRun(t, atClock(9, 15), atClock(10, 30), stations, "", failure{}))
	require.NoError(t, err)
	run := func(hour, minute int) briefing.Finding {
		shown, err = briefing.CarriedRunForTest(shown, differentialRun(t, atClock(hour, minute), atClock(10, 30),
			stations, ownICAO, failure{metar: true, taf: true}))
		require.NoError(t, err)
		return findCheck(t, shown.Findings, ownICAO, rules.CheckThunderstorm)
	}
	for _, at := range [][2]int{{9, 55}, {10, 35}, {10, 47}} {
		f := run(at[0], at[1])
		require.NotNil(t, f.StaleAt, "%v", at)
		assert.Equal(t, atClock(10, 45), f.StaleAt.UTC(), "%v", at)
	}
	stations[otherICAO] = answers{
		metar: metarAnswers(otherICAO)["clear"], taf: tafAnswers(otherICAO)["clear"],
	}

	assert.NotEqual(t, briefing.RatingUnknown, *run(10, 50).Rating)
}
