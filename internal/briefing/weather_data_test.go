package briefing_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func TestExpectedTaf(t *testing.T) {
	t.Parallel()

	day := func(d, hour, minute int) time.Time { return utcTime(2026, time.December, d, hour, minute) }
	summer := func(hour, minute int) time.Time { return utcTime(2027, time.June, 26, hour, minute) }
	now := day(26, 9, 15)
	threeHourly := []string{"0215", "0515", "0815", "1115", "1415", "1715", "2015", "2315"}
	daytime := []string{"0615", "0815", "1115"}
	sent := func(at time.Time, validFrom time.Time, modifiers ...string) *weather.Taf {
		return &weather.Taf{
			IssuedAtUTC: at, ValidFromUTC: validFrom, ValidToUTC: validFrom.Add(30 * time.Hour), Modifiers: modifiers,
		}
	}
	partial := func(validFrom, validTo time.Time) *weather.Taf {
		return &weather.Taf{IssuedAtUTC: validFrom.Add(-45 * time.Minute), ValidFromUTC: validFrom, ValidToUTC: validTo}
	}

	for name, tc := range map[string]struct {
		validity       int
		issues, summer []string
		newest         *weather.Taf
		now            time.Time
		from, to       time.Time
		ahead          bool
		issue          time.Time
	}{
		"the next 3 h issue of a 30 h station": {
			validity: 30, issues: threeHourly, now: now, from: day(26, 14, 0), to: day(26, 16, 0),
			ahead: true, issue: day(26, 11, 15),
		},
		"the next issue serves a window of today": {
			validity: 9, issues: daytime, now: now, from: day(26, 19, 0), to: day(26, 20, 0),
			ahead: true, issue: day(26, 11, 15),
		},
		"the first issue of tomorrow starts after an early flight": {
			validity: 9, issues: daytime, now: day(26, 12, 0), from: day(27, 6, 0), to: day(27, 7, 30),
		},
		"tomorrow's first issue serves a morning flight": {
			validity: 9, issues: daytime, now: day(26, 12, 0), from: day(27, 8, 0), to: day(27, 10, 0),
			ahead: true, issue: day(27, 6, 15),
		},
		"no issue serves a late evening flight": {
			validity: 9, issues: daytime, now: now, from: day(26, 20, 30), to: day(26, 22, 0),
		},
		"tomorrow's issues do not serve this evening": {
			validity: 9, issues: daytime, now: day(26, 12, 5), from: day(26, 19, 0), to: day(26, 20, 0),
		},
		"summer issue times": {
			validity: 9, issues: daytime, summer: []string{"0515"}, now: summer(4, 0),
			from: summer(8, 0), to: summer(9, 0), ahead: true, issue: summer(5, 15),
		},
		"one list all year": {
			validity: 9, issues: daytime, now: summer(4, 0), from: summer(8, 0), to: summer(9, 0),
			ahead: true, issue: summer(6, 15),
		},
		"no list for the season": {
			validity: 9, summer: daytime, now: now, from: day(27, 13, 0), to: day(27, 14, 0), ahead: true,
		},
		"no list": {validity: 9, now: now, from: day(27, 13, 0), to: day(27, 14, 0), ahead: true},
		"no list and the covering one is already out": {
			validity: 24, now: now, from: day(26, 13, 0), to: day(26, 14, 0),
		},
		"a TAF sent early counts as its issue": {
			validity: 30, issues: threeHourly, newest: sent(day(26, 8, 12), day(26, 9, 0)), now: day(26, 8, 13),
			from: day(26, 14, 0), to: day(26, 16, 0), ahead: true, issue: day(26, 11, 15),
		},
		"a correction sent early counts as its issue": {
			validity: 30, issues: threeHourly, newest: sent(day(26, 8, 12), day(26, 9, 0), "COR"),
			now: day(26, 8, 13), from: day(26, 14, 0), to: day(26, 16, 0), ahead: true, issue: day(26, 11, 15),
		},
		"an amendment of the running forecast leaves the issue ahead": {
			validity: 30, issues: threeHourly, newest: sent(day(26, 8, 0), day(26, 8, 0), "AMD"), now: day(26, 8, 5),
			from: day(26, 14, 0), to: day(26, 16, 0), ahead: true, issue: day(26, 8, 15),
		},
		"an amendment which starts where the issue would counts as it": {
			validity: 30, issues: threeHourly, newest: sent(day(26, 8, 12), day(26, 9, 0), "AMD"), now: day(26, 8, 13),
			from: day(26, 14, 0), to: day(26, 16, 0), ahead: true, issue: day(26, 11, 15),
		},
		"a TAF sent more than 30 min early is not the issue": {
			validity: 30, issues: threeHourly, newest: sent(day(26, 7, 40), day(26, 8, 0)), now: day(26, 8, 0),
			from: day(26, 14, 0), to: day(26, 16, 0), ahead: true, issue: day(26, 8, 15),
		},
		"the next one continues the current TAF": {
			validity: 9, issues: daytime, newest: partial(day(26, 6, 0), day(26, 15, 0)), now: now,
			from: day(26, 14, 0), to: day(26, 16, 0), ahead: true, issue: day(26, 11, 15),
		},
		"the next one leaves a gap after the current TAF": {
			validity: 9, issues: daytime, newest: partial(day(26, 6, 0), day(26, 10, 0)), now: now,
			from: day(26, 9, 30), to: day(26, 16, 0),
		},
		"a late TAF stays expected": {
			validity: 9, issues: daytime, now: day(26, 8, 16), from: day(26, 9, 0), to: day(26, 14, 0),
			ahead: true, issue: day(26, 8, 15),
		},
		"from its issue plus the delay the next one is expected": {
			validity: 9, issues: daytime, now: day(26, 9, 5), from: day(26, 12, 0), to: day(26, 14, 0),
			ahead: true, issue: day(26, 11, 15),
		},
		"a TAF which came late is the one of its issue": {
			validity: 9, issues: daytime, newest: &weather.Taf{
				IssuedAtUTC: day(26, 8, 20), ValidFromUTC: day(26, 9, 0), ValidToUTC: day(26, 10, 0),
			}, now: day(26, 9, 4),
			from: day(26, 9, 5), to: day(26, 14, 0),
		},
		"a started window takes the next issue which starts in it": {
			validity: 9, issues: daytime, now: day(26, 9, 10), from: day(26, 9, 0), to: day(26, 14, 0),
			ahead: true, issue: day(26, 11, 15),
		},
		"a started window which ends before the next TAF starts": {
			validity: 9, issues: daytime, now: day(26, 9, 10), from: day(26, 9, 0), to: day(26, 12, 0),
		},
		"a started window keeps to the end of the current TAF": {
			validity: 9, issues: daytime, newest: partial(day(26, 6, 0), day(26, 10, 0)), now: day(26, 9, 10),
			from: day(26, 9, 0), to: day(26, 16, 0),
		},
		"a canceled TAF covers nothing": {
			validity: 9, issues: daytime, newest: &weather.Taf{
				IssuedAtUTC: day(26, 8, 30), ValidFromUTC: day(26, 6, 0), ValidToUTC: day(26, 15, 0),
				Modifiers: []string{"AMD"}, IsCanceled: true,
			}, now: day(26, 9, 10), from: day(26, 10, 0), to: day(26, 14, 0),
		},
		"a NIL TAF covers nothing": {
			validity: 9, issues: daytime, newest: &weather.Taf{
				IssuedAtUTC: day(26, 8, 30), ValidFromUTC: day(26, 6, 0), ValidToUTC: day(26, 15, 0), IsNil: true,
			}, now: day(26, 9, 10), from: day(26, 10, 0), to: day(26, 14, 0),
		},
		"an issue on the hour is valid from the following one": {
			validity: 9, issues: []string{"1200"}, now: now, from: day(26, 12, 30), to: day(26, 14, 0),
		},
		"valid from the window start": {
			validity: 9, issues: []string{"1200"}, now: now, from: day(26, 13, 0), to: day(26, 14, 0),
			ahead: true, issue: day(26, 12, 0),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := validityStation("LZA1")
			st.TafValidityH = &tc.validity
			st.Hours.Taf = &weather.TafHours{
				IssueUTC:       dailyIssues(tc.issues...),
				IssueSummerUTC: dailyIssues(tc.summer...),
			}

			ahead, issue := briefing.ExpectedTafForTest(st, tc.newest, tc.from, tc.to, tc.now)

			assert.Equal(t, tc.ahead, ahead)
			if tc.issue.IsZero() {
				assert.Nil(t, issue)
				return
			}
			require.NotNil(t, issue)
			assert.Equal(t, tc.issue, *issue)
		})
	}
}

func TestEvaluate_TafExpectedAtIssue(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	for name, tc := range map[string]struct {
		raw   string
		issue time.Time
	}{
		"without a TAF":                {"", utcTime(2026, time.December, 26, 11, 15)},
		"with a canceled TAF":          {"TAF LZA1 260900Z 2609/2618 CNL", utcTime(2026, time.December, 26, 11, 15)},
		"after a TAF which ends early": {"TAF LZA1 260500Z 2606/2614 31006KT CAVOK", utcTime(2026, time.December, 26, 11, 15)},
		"after a TAF sent early which ends early": {
			"TAF LZA1 261050Z 2612/2614 31006KT CAVOK", utcTime(2026, time.December, 26, 11, 15),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			at := now
			if strings.Contains(tc.raw, "261050Z") {
				at = utcTime(2026, time.December, 26, 10, 55)
			}
			rep := ownReport(t, at, "", tc.raw)
			validity := 9
			rep.Selected.Station.TafValidityH = &validity
			rep.Selected.Station.Hours.Taf = &weather.TafHours{IssueUTC: dailyIssues("0815", "1115")}

			res := evaluateRole(t, briefing.RoleQuickCheck, at, utcTime(2026, time.December, 26, 14, 0), rep)

			var found bool
			for _, m := range res.InputsStatus.MissingInputs {
				if m.Subject != "LZA1" || m.Source != "taf" {
					continue
				}
				found = true
				if tc.issue.IsZero() {
					assert.Nil(t, m.ExpectedAt)
					continue
				}
				require.NotNil(t, m.ExpectedAt)
				assert.Equal(t, tc.issue, *m.ExpectedAt)
			}
			assert.True(t, found)
		})
	}
}

func TestEvaluate_TafExpectedWithoutTime(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(30*time.Hour),
		ownReport(t, now, "", "TAF LZA1 260500Z 2606/2612 31006KT CAVOK"))

	var found bool
	for _, m := range res.InputsStatus.MissingInputs {
		if m.Subject == "LZA1" && m.Source == "taf" {
			found = true
			assert.Equal(t, briefing.InputStatusNotYetAvailable, m.Status)
			assert.Nil(t, m.ExpectedAt)
		}
	}
	assert.True(t, found)
}

func TestEvaluate_TafWithoutIssueTime(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(time.Hour),
		ownReport(t, now, "", "TAF LZA1 2606/2706 31006KT CAVOK"))

	var found bool
	for _, input := range res.Inputs {
		if input.Source == "taf" && input.ValidFrom != nil {
			found = true
			assert.Nil(t, input.IssuedAt)
		}
	}
	require.True(t, found)
}

func TestEvaluate_TafWithoutStationGivesNoWeather(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	client := weather.NewAWCClient(weather.AWCConfig{
		BaseURL: "https://awc.example.test",
		HTTPClient: &http.Client{Transport: answer(
			"TAF AUTO 260500Z 2606/2706 31006KT CAVOK\n",
		)},
		Now: func() time.Time { return now },
	}, nil)
	res, fetchErr := client.FetchTaf(context.Background(), "LZA1")
	require.ErrorIs(t, fetchErr, weather.ErrStationMismatch)

	rep := ownReport(t, now, "", res.RawText)
	rep.TafFetched, rep.TafFetchErr = true, fetchErr
	evaluated := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(5*time.Hour), rep)

	assert.NotEqual(t, briefing.RatingGreen, evaluated.AutoDirection.Rating)
	for _, f := range evaluated.Findings {
		if f.Rating != nil && *f.CheckCode != rules.CheckDaylight {
			assert.NotEqual(t, briefing.RatingGreen, *f.Rating, *f.CheckCode)
		}
	}
	assertOneInput(t, evaluated, "taf", briefing.InputStatusFailed)
}

func TestEvaluate_UnreadableMetarLinePreventsGreen(t *testing.T) {
	t.Parallel()

	const (
		taf        = "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"
		unreadable = "\nMETAR LZA1 2609OOZ 31030G45KT 0500 +TSRA"
	)
	now := utcTime(2026, time.December, 26, 9, 15)
	for state, metar := range map[string]string{
		"current":  "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
		"stale":    "METAR LZA1 260600Z 31006KT CAVOK 04/M02 Q1022",
		"NIL":      "METAR LZA1 260900Z NIL",
		"canceled": "METAR LZA1 260900Z CNL",
		"no":       "",
	} {
		for name, tc := range map[string]struct {
			lead   time.Duration
			lines  string
			rating string
		}{
			"with the line":             {150 * time.Minute, metar + unreadable, briefing.RatingPurple},
			"without the line":          {150 * time.Minute, metar, briefing.RatingGreen},
			"while METARs do not count": {5 * time.Hour, metar + unreadable, briefing.RatingGreen},
		} {
			t.Run(state+" "+name, func(t *testing.T) {
				t.Parallel()
				rep := ownReport(t, now, "", taf)
				rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw = true, now, tc.lines
				if tc.lines != "" {
					rep.Metar, rep.MetarParseErr = weather.SelectLatestMetar(tc.lines, now)
				}
				res := evaluateRole(t, briefing.RoleQuickCheck, now, now.Add(tc.lead), rep)

				assertWeatherChecks(t, res, tc.rating)
				var want []string
				if strings.Contains(tc.lines, unreadable) {
					want = []string{"LZA1 METAR unreadable report: " + strings.TrimSpace(unreadable)}
				}
				assert.Equal(t, want, notCheckedOf(res, "METAR unreadable"))
			})
		}
	}
}

func assertWeatherChecks(t *testing.T, res briefing.EvalResult, rating string) {
	t.Helper()
	for _, f := range res.Findings {
		if f.CheckCode != nil && *f.CheckCode != rules.CheckDaylight {
			assert.Equal(t, rating, *f.Rating, *f.CheckCode)
		}
	}
}

// answer is a transport which answers each request with one text.
type answer string

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(a))), Request: r}, nil
}
