package briefing_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	oldClear = "TAF LZA1 260515Z 2606/2615 31006KT 9999 FEW040"
	newClear = "TAF LZA1 260815Z 2609/2618 31006KT 9999 FEW040"
)

// handoverNow is after the issue of the new TAF and before its start.
func handoverNow() time.Time { return atClock(8, 55) }

// replacedBy puts the TAF valid now beside the newer one of a report, as a run fetches both.
func replacedBy(t *testing.T, rep briefing.StationReportInput, at time.Time, raw string) briefing.StationReportInput {
	t.Helper()
	briefing.ReplacedTafForTest(&rep, weather.FetchResult{
		StationICAO: rep.Selected.Station.ICAO, Kind: weather.FetchKindTaf, Status: weather.FetchStatusOK,
		RawText: raw, FetchedAt: at,
	}, nil, at)
	require.NotNil(t, rep.Replaced)
	return rep
}

// handover is the own station with a METAR, the newest TAF and the one it replaces.
func handover(t *testing.T, now time.Time, old, newest string) briefing.StationReportInput {
	t.Helper()
	metar := "METAR LZA1 " + now.Add(-5*time.Minute).Format("021504Z") + " 31006KT 9999 FEW040 04/M02 Q1022"
	return replacedBy(t, ownReport(t, now, metar, newest), now, old)
}

func requireRatings(t *testing.T, res briefing.EvalResult, rating string, codes ...string) {
	t.Helper()
	for _, code := range codes {
		f := findCheck(t, res.Findings, "LZA1", code)
		assert.Equal(t, rating, *f.Rating, "%s: %s", code, f.Reason)
	}
}

func forecastChecks() []string {
	return []string{
		rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm, rules.CheckFreezingPrecip,
		rules.CheckSurfaceWind, rules.CheckCrosswind,
	}
}

func tafInputsOf(res briefing.EvalResult) []briefing.SnapshotInput {
	var out []briefing.SnapshotInput
	for _, in := range res.Inputs {
		if in.Source == "taf" && *in.StationICAO == "LZA1" {
			out = append(out, in)
		}
	}
	return out
}

func TestEvaluate_ReplacedTaf(t *testing.T) {
	t.Parallel()

	// the window is 08:45 to 10:00, so both TAFs are needed
	etd := atClock(9, 0)

	t.Run("two clear TAFs cover the window", func(t *testing.T) {
		t.Parallel()
		now := handoverNow()
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, handover(t, now, oldClear, newClear))

		requireRatings(t, res, briefing.RatingGreen, forecastChecks()...)
		assert.Empty(t, res.InputsStatus.MissingInputs)
		inputs := tafInputsOf(res)
		require.Len(t, inputs, 2)
		for i, raw := range []string{newClear, oldClear} {
			assert.Equal(t, briefing.InputStatusOK, inputs[i].Status)
			require.NotNil(t, inputs[i].Payload)
			assert.Equal(t, raw, *inputs[i].Payload)
		}
		assert.Equal(t, atClock(15, 0), *inputs[1].ValidTo, "the input keeps the validity of the report")
	})

	for name, tc := range map[string]struct{ old, rating string }{
		"a hazard before the new start stays": {oldClear + " TEMPO 2608/2610 TSRA", briefing.RatingRed},
		"a group from the new start on does not rate": {
			oldClear + " TEMPO 2609/2612 TSRA", briefing.RatingGreen,
		},
		"a change from the new start on does not rate": {
			oldClear + " FM260930 31006KT 9999 TSRA FEW040CB", briefing.RatingGreen,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := handoverNow()
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, handover(t, now, tc.old, newClear))
			requireRatings(t, res, tc.rating, rules.CheckThunderstorm)
		})
	}

	t.Run("an unknown group of the old one counts", func(t *testing.T) {
		t.Parallel()
		now := handoverNow()
		old := oldClear + " TEMPO 2611/2612 FOOBAR"
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, handover(t, now, old, newClear))
		requireRatings(t, res, briefing.RatingPurple, rules.CheckCeiling, rules.CheckThunderstorm)
	})

	t.Run("covered from now after the new start", func(t *testing.T) {
		t.Parallel()
		now := atClock(9, 20)
		rep := ownReport(t, now, "METAR LZA1 260915Z 31006KT 9999 FEW040 04/M02 Q1022", newClear)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, rep)

		requireRatings(t, res, briefing.RatingGreen, forecastChecks()...)
		assert.Empty(t, res.InputsStatus.MissingInputs)
	})

	t.Run("after the window a newer TAF which misses it covers nothing", func(t *testing.T) {
		t.Parallel()
		now := atClock(10, 30)
		rep := ownReport(t, now, "METAR LZA1 261025Z 31006KT 9999 FEW040 04/M02 Q1022",
			"TAF LZA1 261015Z 2611/2620 31006KT 9999 FEW040")
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, rep)
		requireRatings(t, res, briefing.RatingPurple, rules.CheckCeiling, rules.CheckThunderstorm)
	})

	failed := func(t *testing.T, rep briefing.StationReportInput) briefing.StationReportInput {
		t.Helper()
		briefing.ReplacedTafForTest(&rep, weather.FetchResult{}, weather.ErrUpstreamUnreachable, handoverNow())
		return rep
	}
	answered := func(raw string) func(*testing.T, briefing.StationReportInput) briefing.StationReportInput {
		return func(t *testing.T, rep briefing.StationReportInput) briefing.StationReportInput {
			t.Helper()
			status := weather.FetchStatusOK
			if raw == "" {
				status = weather.FetchStatusEmpty
			}
			briefing.ReplacedTafForTest(&rep, weather.FetchResult{
				Status: status, RawText: raw, FetchedAt: handoverNow(),
			}, nil, handoverNow())
			return rep
		}
	}
	// without the old one, own alone and beside a reference station whose TAF covers
	rated := func(
		t *testing.T,
		without func(*testing.T, briefing.StationReportInput) briefing.StationReportInput,
		alone, covered string,
	) {
		t.Helper()
		now := handoverNow()
		rep := without(t, ownReport(t, now, "METAR LZA1 260850Z 31006KT 9999 FEW040 04/M02 Q1022", newClear))
		reference := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0,
			now, "", "TAF LZA2 260515Z 2606/2615 31006KT 9999 FEW040")

		for _, tc := range []struct {
			rating   string
			stations []briefing.StationReportInput
		}{{alone, []briefing.StationReportInput{rep}}, {covered, []briefing.StationReportInput{rep, reference}}} {
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, tc.stations...)

			requireRatings(t, res, tc.rating, forecastChecks()...)
			var listed []string
			for _, m := range res.InputsStatus.MissingInputs {
				if m.Subject == "LZA1" && m.Source == "taf" {
					listed = append(listed, m.Status)
				}
			}
			assert.Len(t, listed, 1)
			require.Len(t, tafInputsOf(res), 2)
			assert.NotEqual(t, briefing.InputStatusOK, tafInputsOf(res)[1].Status)
		}
	}

	for name, without := range map[string]func(*testing.T, briefing.StationReportInput) briefing.StationReportInput{
		"empty":         answered(""),
		"ended":         answered("TAF LZA1 260215Z 2603/2608 31006KT 9999 FEW040"),
		"not yet valid": answered(newClear),
		"canceled":      answered("TAF LZA1 260515Z 2606/2615 CNL"),
	} {
		t.Run("another TAF stands in when the old one is "+name, func(t *testing.T) {
			t.Parallel()
			rated(t, without, briefing.RatingPurple, briefing.RatingGreen)
		})
	}

	for name, without := range map[string]func(*testing.T, briefing.StationReportInput) briefing.StationReportInput{
		"not fetchable":                       failed,
		"unreadable text":                     answered("TAF LZA1 FOOBAR"),
		"invalid characters":                  answered("TAF LZA1 260515Z 2606/2615 \x00"),
		"from the future":                     answered("TAF LZA1 261115Z 2612/2621 31006KT 9999 FEW040"),
		"not valid with unknown group":        answered(newClear + " FOOBAR"),
		"not valid and without an issue time": answered("TAF LZA1 2610/2618 31006KT 9999 FEW040"),
		"not valid with unconfirmed dates":    answered("TAF LZA1 260515Z 2809/2818 31006KT 9999 FEW040"),
		"ended beside an unreadable one": answered(
			"TAF LZA1 260215Z 2603/2608 31006KT 9999 FEW040=\nTAF LZA1 FOOBAR"),
	} {
		t.Run("no green when the old one is "+name, func(t *testing.T) {
			t.Parallel()
			rated(t, without, briefing.RatingPurple, briefing.RatingPurple)
		})
	}

	t.Run("the old one is not needed for a window which starts later", func(t *testing.T) {
		t.Parallel()
		now := handoverNow()
		rep := handover(t, now, oldClear+" TEMPO 2606/2615 TSRA", newClear)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(12, 0), rep)

		requireRatings(t, res, briefing.RatingGreen, rules.CheckThunderstorm)
		assert.Len(t, tafInputsOf(res), 1)
	})
}

func TestEvaluate_ReplacedTafShortlyAfterWindow(t *testing.T) {
	t.Parallel()

	// the window ends at 09:00, when the new TAF starts
	etd := atClock(8, 0)

	for name, tc := range map[string]struct{ old, newest, rating string }{
		"the old one does not rate from the handover": {
			oldClear + " TEMPO 2609/2610 TSRA", newClear, briefing.RatingGreen,
		},
		"the new one rates from the handover": {
			oldClear, newClear + " TEMPO 2609/2610 TSRA", briefing.RatingAmber,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := handoverNow()
			res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, handover(t, now, tc.old, tc.newest))
			requireRatings(t, res, tc.rating, rules.CheckThunderstorm)
			requireRatings(t, res, briefing.RatingGreen, rules.CheckCeiling)
		})
	}
}

func TestEvaluate_ReplacedTafsAndPrecedence(t *testing.T) {
	t.Parallel()

	now := handoverNow()
	etd := atClock(9, 0)
	other := func(t *testing.T) briefing.StationReportInput {
		t.Helper()
		rep := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now, "",
			"TAF LZA2 260815Z 2609/2618 31006KT 0800 FG BKN002")
		return replacedBy(t, rep, now, "TAF LZA2 260515Z 2606/2615 31006KT 0800 FG BKN002")
	}

	res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, handover(t, now, oldClear, newClear), other(t))

	requireRatings(t, res, briefing.RatingGreen, rules.CheckCeiling, rules.CheckVisibility)
	var notes []briefing.Finding
	for _, f := range res.Findings {
		if f.NoteID != nil && *f.NoteID == briefing.NoteIDOtherStationForecast {
			notes = append(notes, f)
		}
	}
	require.Len(t, notes, 1)
	assert.Equal(t, atClock(8, 15).Format(time.RFC3339), notes[0].Values["issued_at_utc"])
	assert.Len(t, notes[0].InputIDs, 2)
}

// handoverFetcher answers the newest TAF of every station and the one valid now.
type handoverFetcher struct {
	recordingFetcher

	newest, valid string
}

func (f *handoverFetcher) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	results, errs := f.recordingFetcher.FetchBatch(ctx, reqs)
	for i, req := range reqs {
		text := f.newest
		if !req.ReplacedAt.IsZero() {
			text = f.valid
		}
		results[i] = weather.FetchResult{
			StationICAO: req.StationICAO, Kind: req.Kind, Status: weather.FetchStatusOK, RawText: text,
			FetchedAt: handoverNow(),
		}
		if text == "" {
			results[i].Status = weather.FetchStatusEmpty
		}
	}
	return results, errs
}

func TestFetchAndParseStations_AsksForTheReplacedTaf(t *testing.T) {
	t.Parallel()

	hours := &weather.TafHours{IssueUTC: dailyIssues("0815")}
	station := weather.SelectedStation{Station: weather.Station{
		ICAO: "LZA1", Reports: []string{"taf"}, Hours: weather.StationHours{Taf: hours},
	}}
	for name, tc := range map[string]struct {
		newest      string
		windowStart time.Time
		asks        bool
	}{
		"the newest starts after now and the window start": {newClear, atClock(8, 45), true},
		"the newest is valid":                              {oldClear, atClock(8, 45), false},
		"the window starts with the newest":                {newClear, atClock(9, 0), false},
		"no window uses the station":                       {newClear, time.Time{}, false},
		"the newest is canceled": {
			"TAF LZA1 260815Z 2609/2618 CNL", atClock(8, 45), false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fetcher := &handoverFetcher{newest: tc.newest, valid: oldClear}
			svc := briefing.NewService(nil, loadTestRules(t), fetcher, nil, "test", nil)
			starts := map[string]time.Time{}
			if !tc.windowStart.IsZero() {
				starts["LZA1"] = tc.windowStart
			}

			reports := briefing.FetchAndParseStationsForTest(context.Background(), svc,
				[]weather.SelectedStation{station}, handoverNow(), starts)

			// the cache ends the answer when the next issue is due
			require.NotEmpty(t, fetcher.reqs)
			assert.Equal(t, hours, fetcher.reqs[0].TafHours)
			assert.Equal(t, 50*time.Minute, fetcher.reqs[0].TafDelay)
			if !tc.asks {
				require.Len(t, fetcher.reqs, 1)
				assert.Nil(t, reports[0].Replaced)
				return
			}
			require.Len(t, fetcher.reqs, 2)
			assert.Zero(t, fetcher.reqs[0].ReplacedAt)
			assert.Equal(t, atClock(9, 0), fetcher.reqs[1].ReplacedAt)
			require.NotNil(t, reports[0].Replaced)
			require.NotNil(t, reports[0].Replaced.Taf)
			assert.Equal(t, atClock(5, 15), reports[0].Replaced.Taf.IssuedAtUTC)
		})
	}
}

func TestStationStatus_ReplacedTaf(t *testing.T) {
	t.Parallel()

	now := handoverNow()
	station := validityStation("LZA1")
	station.Reports = []string{"taf"}
	rep := makeStationReport(t, station, weather.StationCategoryOwn, 0, 0, 0, now, "", newClear)

	assert.Equal(t, briefing.StationStatusDone, briefing.StationStatusForTest(rep, now))
	assert.Equal(t, briefing.StationStatusDone,
		briefing.StationStatusForTest(replacedBy(t, rep, now, oldClear), now))
	briefing.ReplacedTafForTest(&rep, weather.FetchResult{}, &httpError{http.StatusBadGateway}, now)
	assert.Equal(t, briefing.StationStatusPartial, briefing.StationStatusForTest(rep, now))
}

type httpError struct{ status int }

func (e *httpError) Error() string { return http.StatusText(e.status) }

func TestOutageRule_ReplacedTaf(t *testing.T) {
	t.Parallel()

	const (
		before = "260500Z 2606/2615 27007KT 9999 SCT045"
		after  = "260850Z 2609/2618 27007KT 9999 SCT045"
	)
	// the shown briefing is from before the handover at 09:00 and holds both TAFs of the reference station
	setup := func(t *testing.T) *outageCase {
		t.Helper()
		c := newOutageCase(t)
		c.shownAt = atClock(8, 55)
		c.shown.ETD, c.run.ETD = atClock(9, 0), atClock(9, 0)
		c.shown.ETDBeforeMin, c.run.ETDBeforeMin = 15, 15
		c.shown.ETDAfterMin, c.run.ETDAfterMin = 60, 60
		for _, stations := range []map[string]*testStation{c.shownStations, c.runStations} {
			stations["LZZ2"].category = weather.StationCategoryReference
			for icao, st := range stations {
				st.metar = testAnswer{raw: metarText(icao, "260850Z 27006KT 9999 FEW045 04/M02 Q1022"), at: c.shownAt}
				st.taf = testAnswer{raw: tafText(icao, before), at: c.shownAt}
			}
			stations["LZZ2"].taf.raw = tafText("LZZ2", after)
			stations["LZZ2"].replaced = &testAnswer{raw: tafText("LZZ2", before), at: c.shownAt}
		}
		return c
	}
	broken := func(at time.Time) testAnswer { return testAnswer{err: weather.ErrUpstreamUnreachable, at: at} }

	t.Run("after the handover", func(t *testing.T) {
		t.Parallel()
		c := setup(t)
		c.runAt = atClock(9, 20)
		c.runStations["LZZ2"].replaced = nil
		c.runStations["LZZ1"].metar = broken(c.runAt)
		assert.True(t, c.keeps(t))
	})

	t.Run("the second request fails", func(t *testing.T) {
		t.Parallel()
		c := setup(t)
		c.runAt = atClock(8, 57)
		c.runStations["LZZ2"].replaced = new(broken(c.runAt))
		assert.True(t, c.keeps(t))
	})

	t.Run("an older newest TAF is no news while the pair covers", func(t *testing.T) {
		t.Parallel()
		c := setup(t)
		c.runAt = atClock(8, 57)
		c.runStations["LZZ2"].taf = testAnswer{raw: tafText("LZZ2", before), at: c.runAt}
		c.runStations["LZZ2"].replaced = nil
		c.runStations["LZZ1"].metar = broken(c.runAt)
		assert.True(t, c.keeps(t))
	})

	for name, tc := range map[string]struct {
		shownOld string
		keeps    bool
	}{
		"older than both is no news while the pair covers": {before, true},
		"older than both is news while the pair leaves a gap": {
			"260400Z 2605/2608 27007KT 9999 SCT045", false,
		},
	} {
		t.Run("an answer "+name, func(t *testing.T) {
			t.Parallel()
			c := setup(t)
			c.runAt = atClock(8, 57)
			c.shownStations["LZZ2"].replaced.raw = tafText("LZZ2", tc.shownOld)
			c.runStations["LZZ2"].taf = testAnswer{
				raw: tafText("LZZ2", "260430Z 2605/2615 27008KT 9999 SCT045"), at: c.runAt,
			}
			c.runStations["LZZ2"].replaced = nil
			c.runStations["LZZ1"].metar = broken(c.runAt)
			assert.Equal(t, tc.keeps, c.keeps(t))
		})
	}

	t.Run("another replaced TAF is news", func(t *testing.T) {
		t.Parallel()
		c := setup(t)
		c.runAt = atClock(8, 57)
		c.runStations["LZZ2"].replaced = &testAnswer{
			raw: tafText("LZZ2", "260700Z 2607/2615 27030G45KT 9999 SCT045"), at: c.runAt,
		}
		c.runStations["LZZ1"].metar = broken(c.runAt)
		assert.False(t, c.keeps(t))
	})
}

func TestJobWorker_FetchesTheReplacedTaf(t *testing.T) {
	env := newJobEnv(t)
	upstream := &awcUpstream{hits: map[string]int{}, text: map[string]string{
		"taf:LZZ1":       "TAF LZZ1 260910Z 2611/2620 27007KT 9999 SCT045",
		"taf-valid:LZZ1": "TAF LZZ1 260515Z 2606/2615 27007KT 9999 SCT045",
	}}
	client := weather.NewAWCClient(weather.AWCConfig{
		HTTPClient: &http.Client{Transport: upstream}, Now: env.clock.Now,
		RequestsPerMinute: 100_000, RequestBurst: 1000,
	}, nil)
	env.service = briefing.NewService(
		env.app, loadTestRules(t), client, nil, "test", logging.New(env.logs),
	).WithClock(env.clock.Now)
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)

	env.run(t, worker, flightID, briefing.TriggerCreate, briefing.JobStateSucceeded)

	var tafs []string
	for _, input := range env.latest(t, flightID).Inputs {
		if input.Source == "taf" && *input.StationICAO == "LZZ1" {
			assert.Equal(t, briefing.InputStatusOK, input.Status)
			tafs = append(tafs, *input.Payload)
		}
	}
	assert.ElementsMatch(t, []string{upstream.text["taf:LZZ1"], upstream.text["taf-valid:LZZ1"]}, tafs)
	assert.Equal(t, 1, upstream.hits["taf-valid:LZZ1"])
}

func TestEvaluate_ReplacedTafEnds(t *testing.T) {
	t.Parallel()

	thunderstorm := func(t *testing.T, now, etd time.Time, old, newest string) briefing.Finding {
		t.Helper()
		rep := replacedBy(t, ownReport(t, now, "", newest), now, old)
		res := evaluateRole(t, briefing.RoleQuickCheck, now, etd, rep)
		return findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm)
	}

	t.Run("shortly after the window with the newer one", func(t *testing.T) {
		t.Parallel()
		// the window ends at 08:45 and the new TAF starts at 09:00
		f := thunderstorm(t, atClock(8, 30), atClock(7, 45), oldClear+" FM260850 31006KT 9999 TSRA FEW040CB", newClear)

		assert.Equal(t, briefing.RatingAmber, *f.Rating, f.Reason)
		require.NotNil(t, f.StaleAt)
		assert.Equal(t, atClock(18, 0), f.StaleAt.UTC())
	})

	t.Run("at its own end when the newer one starts later", func(t *testing.T) {
		t.Parallel()
		f := thunderstorm(t, handoverNow(), atClock(9, 0),
			"TAF LZA1 260515Z 2606/2609 31006KT 9999 TSRA FEW040CB",
			"TAF LZA1 260815Z 2610/2618 31006KT 9999 FEW040")

		assert.Equal(t, briefing.RatingRed, *f.Rating, f.Reason)
		require.NotNil(t, f.StaleAt)
		assert.Equal(t, atClock(9, 0), f.StaleAt.UTC())
	})
}

func TestCoverAsPair(t *testing.T) {
	t.Parallel()

	parsed := func(t *testing.T, raw string) *weather.Taf {
		t.Helper()
		taf, err := weather.ParseTaf(raw, handoverNow())
		require.NoError(t, err)
		return taf
	}
	for name, tc := range map[string]struct {
		change func(old, newest *weather.Taf)
		want   bool
	}{
		"both can be trusted": {func(_, _ *weather.Taf) {}, true},
		"two old ones with one issue time": {
			func(old, _ *weather.Taf) { old.SameTime = []*weather.Taf{old} }, false,
		},
		"the old one without an issue time": {
			func(old, _ *weather.Taf) { old.IssuedAtUTC = time.Time{} }, false,
		},
		"the newer one without an issue time": {
			func(_, newest *weather.Taf) { newest.IssuedAtUTC = time.Time{} }, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			old, newest := parsed(t, oldClear), parsed(t, newClear)
			tc.change(old, newest)

			assert.Equal(t, tc.want,
				briefing.CoverAsPairForTest(old, newest, handoverNow(), atClock(10, 0), handoverNow()))
		})
	}
}

// uncoveredItems are the items of the briefing which say that a TAF does not cover the flight window.
func uncoveredItems(res briefing.EvalResult) []string {
	var out []string
	for _, item := range res.NotChecked {
		if strings.Contains(item.Item, "does not cover the flight window") {
			out = append(out, item.Item)
		}
	}
	return out
}

func TestEvaluate_ReplacedTafWhichCannotCover(t *testing.T) {
	t.Parallel()

	t.Run("the missing one is listed once", func(t *testing.T) {
		t.Parallel()
		now := handoverNow()
		rep := ownReport(t, now, "", newClear)
		briefing.ReplacedTafForTest(&rep, weather.FetchResult{}, weather.ErrUpstreamUnreachable, now)

		res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(9, 0), rep)

		assert.Empty(t, uncoveredItems(res))
	})

	t.Run("two with one issue time cover nothing", func(t *testing.T) {
		t.Parallel()
		// the window ends at 09:00, when the new TAF starts
		now, etd := atClock(8, 30), atClock(8, 0)
		twice := oldClear + "\nTAF LZA1 260515Z 2606/2615 31008KT 9999 FEW040"
		rep := replacedBy(t, ownReport(t, now, "", newClear), now, twice)
		// only the aerodrome's own gap is listed beside a TAF which covers
		rep.Selected.Category = weather.StationCategoryReference
		in := quickCheckAt(t, now, etd, rep)
		in.Aerodromes[0].Aerodrome.ICAO = "LZA3"

		res, err := evaluateChecked(t, in)

		require.NoError(t, err)
		assert.NotEmpty(t, uncoveredItems(res))
	})
}

func TestEvaluate_NotYetValidTafCountsAsCovered(t *testing.T) {
	t.Parallel()

	// the window starts before the new TAF and ends after it
	now := atClock(8, 30)
	validity := 9
	st := validityStation("LZA1")
	st.TafValidityH = &validity
	st.Hours.Taf = &weather.TafHours{IssueUTC: dailyIssues("0515", "0815", "1115", "1415")}
	rep := replacedBy(
		t,
		makeStationReport(t, st, weather.StationCategoryOwn, 0, 0, 0, now, "", newClear),
		now,
		oldClear,
	)
	in := quickCheckAt(t, now, atClock(9, 0), rep)
	in.Aerodromes[0].WindowEnd, in.Aerodromes[0].CoreEnd = atClock(19, 0), atClock(19, 0)

	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	gaps := slices.DeleteFunc(res.InputsStatus.MissingInputs, func(m briefing.InputsStatusMissingItem) bool {
		return m.Source != "taf"
	})
	require.Len(t, gaps, 1)
	missing := gaps[0]
	assert.Equal(t, briefing.InputStatusNotYetAvailable, missing.Status)
	require.NotNil(t, missing.ExpectedAt)
	assert.Equal(t, atClock(11, 15), missing.ExpectedAt.UTC())
}

func TestEvaluate_ReplacedTafOfAnotherStationNotFetched(t *testing.T) {
	t.Parallel()

	now := handoverNow()
	other := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now, "",
		"TAF LZA2 260815Z 2609/2618 31006KT 9999 FEW040")
	briefing.ReplacedTafForTest(&other, weather.FetchResult{}, weather.ErrUpstreamUnreachable, now)

	res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(9, 0),
		handover(t, now, oldClear, newClear), other)

	for _, note := range notesOf(res, briefing.NoteIDOtherStationForecast) {
		assert.NotContains(t, note.Reason, "unreadable")
	}
}

func TestEvaluate_ReplacedTafInTransition(t *testing.T) {
	t.Parallel()

	for name, old := range map[string]string{
		"over the new start":      oldClear + " BECMG 2608/2610 TSRA",
		"ending at the new start": oldClear + " BECMG 2608/2609 TSRA",
		"ending with the old one": "TAF LZA1 260515Z 2606/2609 31006KT 9999 FEW040 BECMG 2608/2609 TSRA",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := atClock(8, 30)
			res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(8, 45),
				handover(t, now, old, newClear))

			f := findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm)
			assert.Equal(t, briefing.RatingAmber, *f.Rating, f.Reason)
			assert.Contains(t, f.Reason, "BECMG in transition")
		})
	}
}

func TestEvaluate_ReplacedTafFromTheFuture(t *testing.T) {
	t.Parallel()

	now := handoverNow()
	// issued after now, though its validity holds
	old := "TAF LZA1 260915Z 2606/2615 31006KT 9999 FEW040"
	for name, tc := range map[string]struct{ old, rating string }{
		"it covers nothing": {old, briefing.RatingPurple},
		"its hazards stand": {old + " TEMPO 2608/2610 TSRA", briefing.RatingRed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(9, 0), handover(t, now, tc.old, newClear))
			requireRatings(t, res, tc.rating, rules.CheckThunderstorm)
		})
	}
}

// invalid characters are an answer which cannot be read, not a failed request.
func TestEvaluate_ReplacedTafWithInvalidCharacters(t *testing.T) {
	t.Parallel()

	now := handoverNow()
	rep := ownReport(t, now, "", newClear)
	briefing.ReplacedTafForTest(&rep, weather.FetchResult{}, weather.ErrInvalidWeatherText, now)

	res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(9, 0), rep)

	var items []string
	for _, item := range res.NotChecked {
		items = append(items, item.Item)
	}
	assert.Contains(t, items, "LZA1 TAF until the newest one starts (could not be checked: received, but unreadable)")
}

func TestEvaluate_ReplacedTafBesideAnUntrustedOne(t *testing.T) {
	t.Parallel()

	now := atClock(8, 30)
	storm := oldClear + " TEMPO 2609/2610 TSRA"
	for name, newest := range map[string]string{
		"two with one issue time": newClear + "\nTAF LZA1 260815Z 2609/2618 31008KT 9999 FEW040",
		"from the future":         "TAF LZA1 260915Z 2609/2618 31006KT 9999 FEW040",
		"without an issue time":   "TAF LZA1 2609/2618 31006KT 9999 FEW040",
		"with unconfirmed dates":  "TAF LZA1 260815Z 2809/2818 31006KT 9999 FEW040",
	} {
		for window, tc := range map[string]struct {
			etd    time.Time
			rating string
		}{
			"within the window": {atClock(8, 45), briefing.RatingRed},
			"shortly after it":  {atClock(7, 45), briefing.RatingAmber},
		} {
			t.Run(name+" "+window, func(t *testing.T) {
				t.Parallel()
				rep := handover(t, now, storm, newClear)
				briefing.TafReportForTest(&rep, newest, now)

				res := evaluateRole(t, briefing.RoleQuickCheck, now, tc.etd, rep)

				f := findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm)
				assert.Equal(t, tc.rating, *f.Rating, f.Reason)
			})
		}
		t.Run(name+" at another station", func(t *testing.T) {
			t.Parallel()
			other := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now,
				"", "")
			briefing.TafReportForTest(&other, strings.ReplaceAll(newest, "LZA1", "LZA2"), now)
			other = replacedBy(t, other, now, strings.ReplaceAll(storm, "LZA1", "LZA2"))

			res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(8, 45),
				handover(t, now, oldClear, newClear), other)

			f := findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm)
			assert.Equal(t, briefing.RatingRed, *f.Rating, f.Reason)
		})
	}
}

func TestEvaluate_NoteBesideTheReplacedTaf(t *testing.T) {
	t.Parallel()

	now := handoverNow()
	const newest = "TAF LZA2 260815Z 2609/2618 31006KT 0800 FG BKN002"
	for name, tc := range map[string]struct {
		old    string
		inputs int
	}{
		"none":                 {"", 1},
		"an ended one":         {"TAF LZA2 260215Z 2603/2608 31006KT 0800 FG BKN002", 1},
		"one not valid yet":    {"TAF LZA2 260830Z 2610/2618 31006KT 0800 FG BKN002", 1},
		"a clear one of later": {"TAF LZA2 260915Z 2606/2615 31006KT 9999 FEW040", 1},
		"a storm of later":     {"TAF LZA2 260915Z 2606/2615 31006KT 9999 TS FEW040CB", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			other := makeStationReport(t, validityStation("LZA2"), weather.StationCategoryReference, 10, 90, 0, now,
				"", newest)
			other = replacedBy(t, other, now, tc.old)

			res := evaluateRole(t, briefing.RoleQuickCheck, now, atClock(9, 0),
				handover(t, now, oldClear, newClear), other)

			note := noteOf(t, res, briefing.NoteIDOtherStationForecast)
			assert.Equal(t, atClock(8, 15).Format(time.RFC3339), note.Values["issued_at_utc"])
			assert.Len(t, note.InputIDs, tc.inputs, note.Reason)
		})
	}
}
