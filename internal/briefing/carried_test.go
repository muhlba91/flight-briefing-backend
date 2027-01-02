package briefing_test

import (
	"context"
	"fmt"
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

const (
	stormMetar = "METAR LZZ1 260900Z 27006KT 9999 TSRA FEW045CB 04/M02 Q1022"
	newerTaf   = "TAF LZZ1 260900Z 2609/2618 27008KT 9999 SCT045"
	laterTaf   = "TAF LZZ1 260930Z 2609/2618 27009KT 9999 SCT045"
)

// carryEnv is a briefed quick check of LZZ1 whose METAR of 09:00 reports a thunderstorm, seen at 09:15.
type carryEnv struct {
	*jobEnv

	t        *testing.T
	worker   testWorker
	flightID uuid.UUID
}

// newCarryEnv briefs a departure the given time after 09:15.
func newCarryEnv(t *testing.T, lead time.Duration) *carryEnv {
	t.Helper()
	env := newJobEnv(t)
	env.fetcher.raw = map[string]string{"metar:LZZ1": stormMetar}
	c := &carryEnv{jobEnv: env, t: t, worker: env.start(t, idleConfig())}
	c.flightID = env.flight(t, "LZZ1", nil)
	env.exec(t, `UPDATE app.flight SET etd_utc = $1 WHERE id = $2`, env.clock.Now().Add(lead), c.flightID)
	env.run(t, c.worker, c.flightID, briefing.TriggerCreate, briefing.JobStateSucceeded)
	return c
}

// refresh runs with the reports which cannot be reached and the texts of the others.
func (c *carryEnv) refresh(at time.Time, state string, unreachable []string, raw map[string]string) {
	c.t.Helper()
	c.clock.Set(at)
	c.fetcher.mu.Lock()
	c.fetcher.unreachable, c.fetcher.raw = unreachable, raw
	c.fetcher.mu.Unlock()
	c.run(c.t, c.worker, c.flightID, briefing.TriggerRefresh, state)
}

func (c *carryEnv) detail() briefing.FlightDetail {
	c.t.Helper()
	detail, err := c.service.GetFlight(context.Background(), c.userID, c.flightID)
	require.NoError(c.t, err)
	require.NotNil(c.t, detail.LatestSnapshot)
	return detail
}

func metarInput(t *testing.T, snapshot briefing.SnapshotDetail) briefing.SnapshotInput {
	t.Helper()
	for _, input := range snapshot.Inputs {
		if input.Source == "metar" && *input.StationICAO == "LZZ1" {
			return input
		}
	}
	t.Fatal("no METAR input of LZZ1")
	return briefing.SnapshotInput{}
}

func (c *carryEnv) requireStorm(carried bool) {
	c.t.Helper()
	snapshot := *c.detail().LatestSnapshot
	assert.Equal(c.t, briefing.RatingRed, *findCheck(c.t, snapshot.Findings, "LZZ1", rules.CheckThunderstorm).Rating)
	input := metarInput(c.t, snapshot)
	assert.Equal(c.t, briefing.InputStatusOK, input.Status)
	assert.Equal(c.t, carried, input.CarriedOver)
	assert.Equal(c.t, atClock(9, 15), input.FetchedAt.UTC())
}

func TestJobWorker_KeepsTheReportOfAFailedStationUntilItExpires(t *testing.T) {
	c := newCarryEnv(t, time.Hour)
	c.requireStorm(false)
	unreachable := []string{"metar:LZZ1"}

	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, unreachable, map[string]string{"taf:LZZ1": newerTaf})
	c.requireStorm(true)
	assert.Contains(t, c.detail().LatestSnapshot.InputsStatus.Summary, "LZZ1 METAR not fetched, earlier report used")
	assert.NotContains(t, c.detail().LatestSnapshot.InputsStatus.Summary, "All active weather inputs current")

	c.refresh(atClock(9, 55), briefing.JobStateSucceeded, unreachable, map[string]string{"taf:LZZ1": laterTaf})
	c.requireStorm(true)

	// the METAR of 09:00 expired at 10:30
	c.refresh(
		atClock(10, 31),
		briefing.JobStateSucceeded,
		unreachable,
		map[string]string{"taf:LZZ1": "TAF LZZ1 261000Z 2610/2624 27009KT 9999 SCT045"},
	)
	snapshot := *c.detail().LatestSnapshot
	assert.NotEqual(t, briefing.RatingRed,
		*findCheck(t, snapshot.Findings, "LZZ1", rules.CheckThunderstorm).Rating)
	assert.Equal(t, briefing.InputStatusFailed, metarInput(t, snapshot).Status)
	assert.Contains(t, snapshot.InputsStatus.Summary, "LZZ1 METAR failed")
}

func TestJobWorker_CarriesNothingAfterAnAnswer(t *testing.T) {
	for name, answer := range map[string]struct {
		text  string
		empty bool
	}{
		"which cannot be read": {text: "METAR LZZ1 999999Z"},
		"without a report":     {empty: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCarryEnv(t, time.Hour)
			raw := map[string]string{"taf:LZZ1": newerTaf}
			if answer.empty {
				c.fetcher.empty = []string{"metar:LZZ1"}
			} else {
				raw["metar:LZZ1"] = answer.text
			}
			c.refresh(atClock(9, 35), briefing.JobStateSucceeded, nil, raw)
			input := metarInput(t, *c.detail().LatestSnapshot)
			assert.NotEqual(t, briefing.InputStatusOK, input.Status)
			assert.False(t, input.CarriedOver)

			c.fetcher.empty = nil
			c.refresh(atClock(9, 55), briefing.JobStateSucceeded, []string{"metar:LZZ1"},
				map[string]string{"taf:LZZ1": laterTaf})
			assert.False(t, metarInput(t, *c.detail().LatestSnapshot).CarriedOver)
		})
	}
}

func TestJobWorker_AConfirmedReportIsNoLongerCarried(t *testing.T) {
	c := newCarryEnv(t, time.Hour)
	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, []string{"metar:LZZ1"},
		map[string]string{"taf:LZZ1": newerTaf})

	c.refresh(atClock(9, 55), briefing.JobStateSucceeded, []string{"metar:LZZ8"},
		map[string]string{"metar:LZZ1": stormMetar, "taf:LZZ1": newerTaf})

	assert.False(t, metarInput(t, *c.detail().LatestSnapshot).CarriedOver)
}

// requireNoBetter checks that no weather check of a station turned green which was not before.
func requireNoBetter(t *testing.T, before, after briefing.SnapshotDetail) {
	t.Helper()
	for _, code := range forecastChecks() {
		was := *findCheck(t, before.Findings, "LZZ1", code).Rating
		if was != briefing.RatingGreen {
			assert.NotEqual(t, briefing.RatingGreen, *findCheck(t, after.Findings, "LZZ1", code).Rating, code)
		}
	}
}

// the own TAF ends before the window does, and the second report of the answer is garbled.
func TestJobWorker_ACarriedTafKeepsTheGapOfItsAnswer(t *testing.T) {
	c := newCarryEnv(t, time.Hour)
	c.fetcher.empty = []string{"taf:LZZ8"}
	clearMetar := "METAR LZZ1 260900Z 27006KT 9999 FEW045 04/M02 Q1022"
	short := "TAF LZZ1 260900Z 2609/2610 27008KT 9999 SCT045="
	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, nil, map[string]string{
		"metar:LZZ1": clearMetar, "taf:LZZ1": short + "\nTAF LZZ1 26X900Z 2609/2618 TSRA",
	})
	before := *c.detail().LatestSnapshot
	require.NotEqual(t, briefing.RatingGreen,
		*findCheck(t, before.Findings, "LZZ1", rules.CheckThunderstorm).Rating)

	// each refresh has a new METAR, as one without news keeps the briefing
	for i, at := range []time.Time{atClock(9, 45), atClock(9, 55)} {
		metar := fmt.Sprintf("METAR LZZ1 260900Z 2700%dKT 9999 FEW045 04/M02 Q1022", i+7)
		c.refresh(at, briefing.JobStateSucceeded, []string{"taf:LZZ1"}, map[string]string{"metar:LZZ1": metar})
		requireNoBetter(t, before, *c.detail().LatestSnapshot)
	}
}

// the METAR counts from 3 h before the departure at 13:00, and is carried twice before that.
func TestJobWorker_ACarriedMetarKeepsItsGapWhileItIsContext(t *testing.T) {
	c := newCarryEnv(t, 3*time.Hour+45*time.Minute)
	metar := "METAR LZZ1 260900Z 27006KT 9999 FEW045 04/M02 Q1022"
	c.refresh(atClock(9, 20), briefing.JobStateSucceeded, nil,
		map[string]string{"metar:LZZ1": metar + "\nMETAR LZZ1 26X900Z TSRA", "taf:LZZ1": newerTaf})
	unreachable := []string{"metar:LZZ1"}
	// each refresh has a newer TAF, as one without news keeps the briefing
	issuedAt := func(at string) map[string]string {
		return map[string]string{"taf:LZZ1": strings.Replace(newerTaf, "260900Z", at, 1)}
	}
	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, unreachable, issuedAt("260910Z"))
	c.refresh(atClock(9, 50), briefing.JobStateSucceeded, unreachable, issuedAt("260920Z"))

	c.refresh(atClock(10, 5), briefing.JobStateSucceeded, unreachable, map[string]string{"taf:LZZ1": laterTaf})

	storm := findCheck(t, c.detail().LatestSnapshot.Findings, "LZZ1", rules.CheckThunderstorm)
	assert.NotEqual(t, briefing.RatingGreen, *storm.Rating)
}

func TestJobWorker_KeepsEveryReportOfTheSameIssueTime(t *testing.T) {
	for source, answer := range map[string]string{
		"metar": "METAR LZZ1 260900Z 27006KT 9999 FEW045 04/M02 Q1022\n" +
			"METAR LZZ1 260900Z 27006KT 9999 TSRA FEW045CB 04/M02 Q1022",
		"taf": "TAF LZZ1 260900Z 2609/2618 27008KT 9999 SCT045=\n" +
			"TAF LZZ1 260900Z 2609/2618 27008KT 9999 TSRA SCT045CB=",
	} {
		t.Run(source, func(t *testing.T) {
			c := newCarryEnv(t, time.Hour)
			texts := map[string]string{"metar:LZZ1": "METAR LZZ1 260900Z 27006KT 9999 FEW045 04/M02 Q1022"}
			texts[source+":LZZ1"] = answer
			c.refresh(atClock(9, 35), briefing.JobStateSucceeded, nil, texts)
			delete(texts, source+":LZZ1")

			for i, at := range []time.Time{atClock(9, 45), atClock(9, 55)} {
				texts["metar:LZZ8"] = fmt.Sprintf("METAR LZZ8 260900Z 2700%dKT 9999 FEW045 04/M02 Q1022", i+7)
				c.refresh(at, briefing.JobStateSucceeded, []string{source + ":LZZ1"}, texts)
				storm := findCheck(t, c.detail().LatestSnapshot.Findings, "LZZ1", rules.CheckThunderstorm)
				assert.Equal(t, briefing.RatingRed, *storm.Rating, at)
			}
		})
	}
}

// the own METAR with a garbled line does not count as complete, so that the other station still rates.
func TestJobWorker_ACarriedOwnMetarWithAGapStaysIncomplete(t *testing.T) {
	c := newCarryEnv(t, time.Hour)
	texts := map[string]string{
		"metar:LZZ1": "METAR LZZ1 260900Z 27006KT 9999 FEW045 04/M02 Q1022\nMETAR LZZ1 26X900Z TSRA",
		"metar:LZZ8": "METAR LZZ8 260900Z 27006KT 0500 FG OVC002 04/04 Q1022",
	}
	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, nil, texts)
	before := *c.detail().LatestSnapshot
	require.Equal(t, briefing.RatingRed, *findCheck(t, before.Findings, "LZZ1", rules.CheckVisibility).Rating)

	texts["taf:LZZ1"] = laterTaf
	c.refresh(atClock(9, 55), briefing.JobStateSucceeded, []string{"metar:LZZ1"}, texts)

	snapshot := *c.detail().LatestSnapshot
	require.True(t, metarInput(t, snapshot).CarriedOver)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, snapshot.Findings, "LZZ1", rules.CheckVisibility).Rating)
}

// a newer TAF from 11:00 is out, and only the request for the one valid now fails.
func TestJobWorker_CarriesTheReplacedTafAlone(t *testing.T) {
	const (
		fog    = "TAF LZZ1 260800Z 2609/2618 27007KT 0400 FG VV001"
		newest = "TAF LZZ1 260900Z 2611/2620 27008KT 9999 SCT045"
	)
	// the window of the departure at 12:15 starts at 12:00 and the refresh window at 10:15
	for name, tc := range map[string]struct {
		lead   time.Duration
		at     time.Time
		newest string
		inTime bool
	}{
		"within the window": {lead: time.Hour, at: atClock(9, 35), newest: newest, inTime: true},
		"from before the window": {
			lead: 3 * time.Hour, at: atClock(10, 20), newest: "TAF LZZ1 260910Z 2614/2623 27008KT 9999 SCT045",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCarryEnv(t, tc.lead)
			c.fetcher.empty = []string{"taf:LZZ8"}
			c.refresh(atClock(9, 20), briefing.JobStateSucceeded, nil, map[string]string{"taf:LZZ1": fog})

			c.refresh(tc.at, briefing.JobStateSucceeded, []string{"replaced:LZZ1"},
				map[string]string{"taf:LZZ1": tc.newest})

			detail := c.detail()
			var carried []string
			for _, input := range detail.LatestSnapshot.Inputs {
				if input.CarriedOver {
					carried = append(carried, *input.Payload)
				}
			}
			assert.Equal(t, []string{fog}, carried)
			assert.Contains(t, detail.LatestSnapshot.InputsStatus.Summary,
				"LZZ1 TAF not fetched, earlier report used")
			assert.Equal(t, tc.inTime, detail.Flight.CheckedInTime)
		})
	}
}

// an empty answer which is older than a carried report is news, as that one is no baseline.
func TestOutageRule_ACarriedReportIsNoBaseline(t *testing.T) {
	t.Parallel()

	o := newOutageCase(t)
	o.outage()
	shown := []briefing.StationReportInput{
		stationReport("LZZ1", o.shownStations["LZZ1"], o.shownAt),
		stationReport("LZZ2", o.shownStations["LZZ2"], o.shownAt),
	}
	shown[0].MetarCarried = true
	o.shown.Aerodromes = slices.Clone(o.shown.Aerodromes)
	o.shown.Aerodromes[0].Stations = shown
	o.runStations["LZZ1"].metar = testAnswer{at: utcTime(2026, time.December, 26, 9, 0)}

	assert.False(t, o.keeps(t))
}

func TestJobWorker_ACarriedTafStillRates(t *testing.T) {
	c := newCarryEnv(t, time.Hour)
	clearMetar := "METAR LZZ1 260930Z 27006KT 9999 FEW045 04/M02 Q1022"
	fog := "TAF LZZ1 260900Z 2609/2618 27008KT 0400 FG VV001"
	c.refresh(atClock(9, 35), briefing.JobStateSucceeded, nil, map[string]string{"taf:LZZ1": fog})

	c.refresh(atClock(9, 55), briefing.JobStateSucceeded, []string{"taf:LZZ1"},
		map[string]string{"metar:LZZ1": clearMetar})

	snapshot := *c.detail().LatestSnapshot
	visibility := findCheck(t, snapshot.Findings, "LZZ1", rules.CheckVisibility)
	assert.Equal(t, briefing.RatingRed, *visibility.Rating)
	for _, input := range snapshot.Inputs {
		if input.Source == "taf" && *input.StationICAO == "LZZ1" {
			assert.True(t, input.CarriedOver)
			assert.Equal(t, fog, *input.Payload)
		}
	}
	assert.Contains(t, snapshot.InputsStatus.Summary, "LZZ1 TAF not fetched, earlier report used")
}

// the refresh window of a departure at 12:15 starts at 10:15.
func TestJobWorker_AReportCarriedFromBeforeTheWindowIsNotCheckedInTime(t *testing.T) {
	c := newCarryEnv(t, 3*time.Hour)

	c.refresh(atClock(10, 20), briefing.JobStateSucceeded, []string{"metar:LZZ1"},
		map[string]string{"taf:LZZ1": newerTaf})

	c.requireStorm(true)
	detail := c.detail()
	assert.False(t, detail.Flight.CheckedInTime)
	assert.False(t, detail.LatestSnapshot.CheckedInTime)
	listed, _, err := c.service.ListFlights(context.Background(), c.userID, nil)
	require.NoError(t, err)
	assert.False(t, listed[0].CheckedInTime)
	storm := findCheck(t, detail.LatestSnapshot.Findings, "LZZ1", rules.CheckThunderstorm)
	require.NotNil(t, storm.StaleAt)
	assert.Equal(t, atClock(10, 15), storm.StaleAt.UTC())
}

func TestJobWorker_ATotalOutageAcrossTheRefreshWindowKeepsTheBriefing(t *testing.T) {
	c := newCarryEnv(t, 3*time.Hour)
	before := c.detail().LatestSnapshot

	c.fetcher.mu.Lock()
	c.fetcher.down = weather.ErrUpstreamUnreachable
	c.fetcher.mu.Unlock()
	c.refresh(atClock(10, 20), briefing.JobStateFailed, nil, nil)

	assert.Equal(t, before.Computed["evaluated_at"], c.detail().LatestSnapshot.Computed["evaluated_at"])
	assert.Equal(t, int64(1), c.snapshots(t, c.flightID))
}

// a shown briefing with two TAFs of a station, which both fail now, brings both back.
func TestCarryOver(t *testing.T) {
	t.Parallel()

	const (
		old    = "TAF LZZ1 260800Z 2609/2618 27007KT 0500 FG VV001"
		newest = "TAF LZZ1 260900Z 2611/2620 27007KT 9999 SCT045"
	)
	shownTAF := func(raw string, from, to int) briefing.SnapshotInput {
		station := "LZZ1"
		validFrom, validTo := atClock(from, 0), atClock(to, 0)
		return briefing.SnapshotInput{
			Source: "taf", Subject: "LZZ1", StationICAO: &station, Status: briefing.InputStatusOK,
			ValidFrom: &validFrom, ValidTo: &validTo, FetchedAt: atClock(9, 15), Payload: &raw,
		}
	}
	metarRaw := "METAR LZZ1 260900Z 27006KT 9999 FEW045 04/M02 Q1022"
	station := "LZZ1"
	shown := briefing.SnapshotDetail{Inputs: []briefing.SnapshotInput{
		shownTAF(old, 9, 18), shownTAF(newest, 11, 20),
		{
			Source: "metar", Subject: "LZZ1", StationICAO: &station, Status: briefing.InputStatusOK,
			FetchedAt: atClock(9, 15), Payload: &metarRaw,
		},
	}}
	failed := func(err error) []briefing.StationReportInput {
		report := briefing.StationReportInput{Selected: weather.SelectedStation{
			Station:  weather.Station{ICAO: "LZZ1", Reports: []string{"metar", "taf"}},
			Category: weather.StationCategoryOwn,
		}}
		briefing.ReportsForTest(&report, weather.FetchResult{}, err, weather.FetchResult{}, err, atClock(9, 35))
		return []briefing.StationReportInput{report}
	}
	carry := func(at time.Time, err error) briefing.StationReportInput {
		return briefing.CarryOverForTest(shown, failed(err), at, loadTestRules(t))[0]
	}

	got := carry(atClock(9, 35), weather.ErrUpstreamStatus)
	require.NotNil(t, got.Taf)
	assert.Equal(t, atClock(11, 0), got.Taf.ValidFromUTC.UTC())
	assert.True(t, got.TafCarried)
	assert.Equal(t, atClock(9, 15), got.TafFetchedAt.UTC())
	require.NotNil(t, got.Replaced)
	assert.Equal(t, atClock(9, 0), got.Replaced.Taf.ValidFromUTC.UTC())
	assert.True(t, got.Replaced.Carried)
	assert.True(t, got.MetarCarried)
	require.NoError(t, got.MetarFetchErr)

	// a gap of any kind can stand for a report which is not kept
	shown.InputsStatus.MissingInputs = []briefing.InputsStatusMissingItem{
		{Subject: "LZZ1", Source: "taf", Status: briefing.InputStatusMissing},
		{Subject: "LZZ1", Source: "metar", Status: briefing.InputStatusNotYetAvailable},
	}
	gaps := carry(atClock(9, 35), weather.ErrUpstreamStatus)
	assert.True(t, gaps.TafCarriedPartly)
	assert.True(t, gaps.MetarCarriedPartly)

	// a METAR lasts 90 min from its issue, a TAF until the end of its validity
	assert.False(t, carry(atClock(10, 30), weather.ErrUpstreamStatus).MetarCarried)
	assert.True(t, carry(atClock(10, 29), weather.ErrUpstreamStatus).MetarCarried)
	assert.False(t, carry(atClock(20, 0), weather.ErrUpstreamStatus).TafCarried)
	// only an outage carries, not an answer which cannot be used
	refused := carry(atClock(9, 35), weather.ErrInvalidWeatherText)
	assert.False(t, refused.MetarCarried || refused.TafCarried)
}

// a newer TAF which cannot be trusted replaces nothing, also once it is valid, so the one before it is carried.
func TestCarryOver_KeepsTheTafWhichNothingReplaces(t *testing.T) {
	t.Parallel()

	const before = "TAF LZA1 260500Z 2606/2615 31030G45KT 0500 +TSRA FG OVC002"
	for name, newest := range map[string]string{
		"two of one issue time": "TAF LZA1 260900Z 2610/2619 31006KT 9999 FEW045=\n" +
			"TAF LZA1 260900Z 2610/2619 31008KT 9999 FEW045",
		"issued in the future": "TAF LZA1 261100Z 2610/2619 31006KT 9999 FEW045",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stations := map[string]answers{ownICAO: {
				metar: metarAnswers(ownICAO)["clear"], taf: newest, replaced: before,
			}}
			first, err := briefing.CarriedRunForTest(briefing.SnapshotDetail{},
				differentialRun(t, atClock(9, 15), atClock(10, 5), stations, "", failure{}))
			require.NoError(t, err)
			// without its findings nothing is held, so the carried reports rate alone
			first.Findings = nil

			stations[ownICAO] = answers{metar: metarAnswers(ownICAO)["clear"], taf: newest}
			after, err := briefing.CarriedRunForTest(first,
				differentialRun(t, atClock(10, 5), atClock(10, 5), stations, ownICAO, failure{taf: true}))

			require.NoError(t, err)
			assert.Equal(t, briefing.RatingRed,
				*findCheck(t, after.Findings, ownICAO, rules.CheckThunderstorm).Rating)
		})
	}
}

// a carried TAF is judged as of its fetch: a later run learns nothing which makes its issue time trustworthy.
func TestCarryOver_JudgesACarriedTafAtItsFetch(t *testing.T) {
	t.Parallel()

	run := func(shown briefing.SnapshotDetail, now time.Time, tafErr error) briefing.SnapshotDetail {
		station := validityStation(ownICAO)
		station.Hours.Taf = &weather.TafHours{IssueUTC: dailyIssues("0900", "1200")}
		rep := briefing.StationReportInput{Selected: weather.SelectedStation{
			Station: station, Category: weather.StationCategoryOwn,
		}}
		answer := func(raw string) weather.FetchResult {
			return weather.FetchResult{
				StationICAO: ownICAO,
				Status:      weather.FetchStatusOK,
				RawText:     raw,
				FetchedAt:   now,
			}
		}
		briefing.ReportsForTest(&rep, answer(metarAnswers(ownICAO)["clear"]), nil,
			answer("TAF LZA1 260945Z 2609/2618 31030G45KT 0500 +TSRA FG OVC002"), tafErr, now)
		out, err := briefing.CarriedRunForTest(shown, quickCheckAt(t, now, atClock(14, 0), rep))
		require.NoError(t, err)
		return out
	}
	before := run(briefing.SnapshotDetail{}, atClock(9, 15), nil)
	was := findCheck(t, before.Findings, ownICAO, rules.CheckThunderstorm)
	before.Findings = nil

	after := run(before, atClock(9, 55), weather.ErrUpstreamUnreachable)

	is := findCheck(t, after.Findings, ownICAO, rules.CheckThunderstorm)
	assert.Equal(t, was.StaleAt, is.StaleAt)
	assert.Contains(t, after.InputsStatus.Summary, "LZA1 TAF failed")
}
