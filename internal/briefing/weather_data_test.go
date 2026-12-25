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

func TestExpectedTaf_FollowsTheIssueCycle(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 15)
	today := utcTime(2026, time.December, 26, 14, 0)
	tomorrow := utcTime(2026, time.December, 27, 14, 0)
	hours := func(v int) *int { return &v }
	at := func(day, hour int) *time.Time {
		v := utcTime(2026, time.December, day, hour, 0)
		return &v
	}

	for name, tc := range map[string]struct {
		validity  *int
		closed    bool
		windowEnd time.Time
		ahead     bool
		start     *time.Time
	}{
		"3 h validity is issued every 3 h":   {hours(3), false, today, true, at(26, 12)},
		"9 h validity is issued every 3 h":   {hours(9), false, tomorrow, true, at(27, 6)},
		"12 h validity is issued every 6 h":  {hours(12), false, tomorrow, true, at(27, 6)},
		"24 h validity is issued every 6 h":  {hours(24), false, tomorrow, true, at(26, 18)},
		"the covering one is already out":    {hours(24), false, today, false, nil},
		"no time without a known validity":   {nil, false, tomorrow, true, nil},
		"near window without known validity": {nil, false, today, false, nil},
		"no time outside the station hours":  {hours(24), true, tomorrow, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := validityStation("LZA1")
			st.TafValidityH = tc.validity
			if tc.closed {
				st.Hours = weather.StationHours{Metar: &weather.MetarHours{WinterUTC: "07:00-17:00", IntervalMin: 30}}
			}

			ahead, start := briefing.ExpectedTafForTest(st, tc.windowEnd, now)

			assert.Equal(t, tc.ahead, ahead)
			assert.Equal(t, tc.start, start)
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
				if metar != "" && tc.lines != metar {
					want = []string{"LZA1 METAR unparseable report line(s) (1)"}
				}
				assert.Equal(t, want, unknownMetarGroups(res))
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

func unknownMetarGroups(res briefing.EvalResult) []string {
	var listed []string
	for _, item := range res.NotChecked {
		if strings.Contains(item.Item, "LZA1 METAR") && item.Reason == briefing.ReasonUnknownGroup {
			listed = append(listed, item.Item)
		}
	}
	return listed
}

// answer is a transport which answers each request with one text.
type answer string

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(a))), Request: r}, nil
}
