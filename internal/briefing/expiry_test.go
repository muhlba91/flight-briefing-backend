package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	noonClear = "TAF LZA1 261115Z 2612/2621 31006KT 9999 FEW040"
	noonFog   = "TAF LZA1 261115Z 2612/2621 31006KT 0500 FG TS FEW040CB"
	morning   = "TAF LZA1 260815Z 2609/2618 31006KT 9999 FEW040"
)

// expiryReport is the own station with listed TAF issue times, whose reports were fetched at fetched.
func expiryReport(t *testing.T, fetched time.Time, metar, taf string) briefing.StationReportInput {
	t.Helper()
	st := validityStation("LZA1")
	st.Hours.Taf = &weather.TafHours{IssueUTC: dailyIssues("0515", "0815", "1115", "1415", "1715")}
	return makeStationReport(t, st, weather.StationCategoryOwn, 0, 0, 0, fetched, metar, taf)
}

type expiryRun struct {
	role     string
	now, etd time.Time
	window   time.Duration
}

func (r expiryRun) findings(t *testing.T, reports ...briefing.StationReportInput) []briefing.Finding {
	t.Helper()
	in := quickCheckAt(t, r.now, r.etd, reports...)
	in.RefreshWindow = r.window
	if r.role != "" {
		ad := &in.Aerodromes[0]
		ad.Role, ad.TargetTime = r.role, r.etd
		ad.WindowStart, ad.WindowEnd = r.etd.Add(-15*time.Minute), r.etd.Add(time.Hour)
		ad.CoreStart, ad.CoreEnd = ad.WindowStart, ad.WindowEnd
	}
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)
	return res.Findings
}

// requireEnd checks the end of every check which the TAF rates.
func requireEnd(t *testing.T, findings []briefing.Finding, end time.Time) {
	t.Helper()
	for _, code := range forecastChecks() {
		f := findCheck(t, findings, "LZA1", code)
		require.NotNil(t, f.StaleAt, code)
		assert.Equal(t, end, f.StaleAt.UTC(), "%s %s", code, *f.Rating)
	}
}

func TestEvaluate_RatingEndsWhenTheNextForecastIsDue(t *testing.T) {
	t.Parallel()

	arrival := expiryRun{role: briefing.RoleDestination, now: atClock(12, 0), etd: atClock(12, 30)}
	for name, taf := range map[string]string{"green": noonClear, "red": noonFog} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			findings := arrival.findings(t, expiryReport(t, arrival.now, "", taf))
			requireEnd(t, findings, atClock(15, 5))
			for _, code := range forecastChecks() {
				f := findCheck(t, findings, "LZA1", code)
				assert.Equal(t, "2026-12-26T15:05:00Z", f.Values["next_forecast_due_utc"], code)
			}
		})
	}

	late := expiryRun{role: briefing.RoleDestination, now: atClock(15, 10), etd: atClock(15, 30)}
	t.Run("fetched after it is due, the one after counts", func(t *testing.T) {
		t.Parallel()
		requireEnd(t, late.findings(t, expiryReport(t, late.now, "", noonClear)), atClock(18, 5))
	})
	t.Run("a cached answer keeps its end", func(t *testing.T) {
		t.Parallel()
		requireEnd(t, late.findings(t, expiryReport(t, atClock(12, 0), "", noonClear)), atClock(15, 5))
	})
	t.Run("capped by the end of the forecast", func(t *testing.T) {
		t.Parallel()
		taf := "TAF LZA1 261115Z 2612/2614 31006KT 9999 FEW040"
		requireEnd(t, arrival.findings(t, expiryReport(t, arrival.now, "", taf)), atClock(14, 0))
	})
	t.Run("a handover counts from the new one", func(t *testing.T) {
		t.Parallel()
		now := handoverNow()
		old := "TAF LZA1 260515Z 2606/2615 31006KT 9999 FEW040"
		run := expiryRun{role: briefing.RoleDestination, now: now, etd: atClock(9, 0)}
		rep := replacedBy(t, expiryReport(t, now, "", morning), now, old)
		requireEnd(t, run.findings(t, rep), atClock(12, 5))
	})
	t.Run("a station without issue times keeps the end of the forecast", func(t *testing.T) {
		t.Parallel()
		findings := arrival.findings(t, ownReport(t, arrival.now, "", noonClear))
		requireEnd(t, findings, atClock(21, 0))
		assert.NotContains(t, findCheck(t, findings, "LZA1", rules.CheckCeiling).Values, "next_forecast_due_utc")
	})
}

func TestEvaluate_RatingEndsAtTheRefreshWindow(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	foggy := "TAF LZA1 260815Z 2609/2618 31006KT 0500 FG TS FEW040CB"
	for name, tc := range map[string]struct {
		window time.Duration
		role   string
		taf    string
		end    time.Time
	}{
		"green":                       {0, "", morning, atClock(10, 0)},
		"red":                         {0, "", foggy, atClock(10, 0)},
		"a window of 1 h":             {time.Hour, "", morning, atClock(11, 0)},
		"an arrival is briefed early": {0, briefing.RoleDestination, morning, atClock(10, 0)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := expiryRun{role: tc.role, now: now, etd: atClock(12, 0), window: tc.window}
			requireEnd(t, run.findings(t, expiryReport(t, now, "", tc.taf)), tc.end)
		})
	}

	t.Run("a clear METAR within the window sets the end", func(t *testing.T) {
		t.Parallel()
		run := expiryRun{now: now, etd: atClock(11, 15), window: 150 * time.Minute}
		metar := "METAR LZA1 260850Z 31006KT 9999 FEW040 04/M02 Q1022"
		// also beside a forecast which is worse in every check
		for _, taf := range []string{morning, "TAF LZA1 260815Z 2609/2618 22040KT 0500 FG TS FZRA BKN002CB"} {
			requireEnd(t, run.findings(t, expiryReport(t, now, metar, taf)), atClock(10, 20))
		}
	})

	t.Run("a TAF cached before is not expired within the window", func(t *testing.T) {
		t.Parallel()
		run := expiryRun{role: briefing.RoleDestination, now: atClock(9, 30), etd: atClock(10, 0)}
		requireEnd(t, run.findings(t, expiryReport(t, atClock(8, 30), "", morning)), atClock(12, 5))
	})

	t.Run("a finding without a report has no end", func(t *testing.T) {
		t.Parallel()
		rep := expiryReport(t, now, "", "")
		rep.TafFetched, rep.TafFetchErr, rep.TafFetchedAt = true, weather.ErrUpstreamUnreachable, now
		run := expiryRun{now: now, etd: atClock(12, 0)}
		for _, f := range run.findings(t, rep) {
			if f.CheckCode != nil && *f.CheckCode != rules.CheckDaylight && *f.CheckCode != rules.CheckCrosswind &&
				*f.CheckCode != rules.CheckTailwind {
				assert.Nil(t, f.StaleAt, *f.CheckCode)
			}
		}
	})
}

func TestEvaluate_NamesTheRefreshWindow(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	ceiling := func(t *testing.T, etd time.Time) briefing.Finding {
		t.Helper()
		run := expiryRun{now: now, etd: etd}
		return findCheck(t, run.findings(t, expiryReport(t, now, "", morning)), "LZA1", rules.CheckCeiling)
	}

	assert.Equal(t, "2026-12-26T10:00:00Z", ceiling(t, atClock(12, 0)).Values["departure_refresh_utc"])
	assert.NotContains(t, ceiling(t, atClock(10, 0)).Values, "departure_refresh_utc")
}

func TestEvaluate_UnknownCheckHasNoEnd(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	in := quickCheckAt(t, now, atClock(12, 0), expiryReport(t, now, "", morning))
	in.Aerodromes[0].Runways = nil

	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	f := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	require.Equal(t, briefing.RatingUnknown, *f.Rating)
	require.NotEmpty(t, f.InputIDs)
	// only the end of the reference data, months later
	require.NotNil(t, f.StaleAt)
	assert.Greater(t, f.StaleAt.Sub(now), 24*time.Hour)
	assert.NotContains(t, f.Values, "departure_refresh_utc")
	assert.NotContains(t, f.Values, "next_forecast_due_utc")
}

func TestEvaluate_TafFromTheFutureIsNoIssue(t *testing.T) {
	t.Parallel()

	// the TAF of 08:15 is read before its time
	now := atClock(7, 0)
	arrival := expiryRun{role: briefing.RoleDestination, now: now, etd: atClock(12, 0)}

	t.Run("for the end of a rating", func(t *testing.T) {
		t.Parallel()
		taf := "TAF LZA1 260815Z 2609/2618 31006KT 0500 FG TS FEW040CB"
		f := findCheck(t, arrival.findings(t, expiryReport(t, now, "", taf)), "LZA1", rules.CheckThunderstorm)

		require.NotNil(t, f.StaleAt)
		assert.Equal(t, atClock(9, 5), f.StaleAt.UTC())
	})

	t.Run("for the expected issue", func(t *testing.T) {
		t.Parallel()
		rep := expiryReport(t, now, "", "TAF AMD LZA1 260815Z 2609/2618 CNL")
		validity := 9
		rep.Selected.Station.TafValidityH = &validity
		res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(10, 0), rep))
		require.NoError(t, err)

		var expected []time.Time
		for _, m := range res.InputsStatus.MissingInputs {
			if m.Source == "taf" && m.ExpectedAt != nil {
				expected = append(expected, m.ExpectedAt.UTC())
			}
		}
		assert.Equal(t, []time.Time{atClock(8, 15)}, expected)
	})
}

// dailyIssues are issue times which apply on every day.
func dailyIssues(times ...string) []weather.TafIssue {
	var out []weather.TafIssue
	for _, at := range times {
		out = append(out, weather.TafIssue{At: at})
	}
	return out
}
