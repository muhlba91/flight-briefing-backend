package weather_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// the answer is fetched at 13:00, and the next forecast is due 20 min after its 12:50 issue.
func TestAWCClient_TafCacheEndsWhenTheNextOneIsDue(t *testing.T) {
	t.Parallel()

	upstream := &replacedUpstream{}
	clock := newCacheClock(0)
	client := replacedClient(upstream, clock)
	request := weather.FetchRequest{
		StationICAO: "LZA1", Kind: weather.FetchKindTaf, TafDelay: 20 * time.Minute,
		TafHours: &weather.TafHours{IssueUTC: dailyIssues("1215", "1250")},
	}
	fetch := func() {
		_, errs := client.FetchBatch(context.Background(), []weather.FetchRequest{request})
		require.NoError(t, errs[0])
	}

	fetch()
	clock.Advance(10*time.Minute - time.Second)
	fetch()
	require.Equal(t, 1, upstream.requests(), "cached")

	clock.Advance(time.Second)
	fetch()
	assert.Equal(t, 2, upstream.requests(), "due")
}

// issueStation lists its TAF issue times for the whole year, and others for the summer.
func issueStation(winter, summer []string) weather.Station {
	return weather.Station{ICAO: "LZA1", Hours: weather.StationHours{
		Taf: &weather.TafHours{IssueUTC: dailyIssues(winter...), IssueSummerUTC: dailyIssues(summer...)},
	}}
}

func TestStation_NextTafDueAfterAnAmendment(t *testing.T) {
	t.Parallel()

	at := func(hour, minute int) time.Time {
		return time.Date(2026, time.December, 26, hour, minute, 0, 0, time.UTC)
	}
	// it starts before the routine TAF of 08:15 would, so that one is still ahead
	amended := &weather.Taf{IssuedAtUTC: at(8, 30), ValidFromUTC: at(8, 0), Modifiers: []string{"AMD"}}

	due, ok := issueStation([]string{"0515", "0815", "1115"}, nil).NextTafDue(amended, at(8, 40), 50*time.Minute)

	require.True(t, ok)
	assert.Equal(t, at(9, 5), due)
}

// summer time in Austria changes at 01:00 UTC, so an issue of that day takes the season of its own time.
func TestStation_NextTafDueOnTheDayTheSeasonChanges(t *testing.T) {
	t.Parallel()

	station := issueStation([]string{"0615"}, []string{"0515"})
	for name, tc := range map[string]struct{ fetched, due time.Time }{
		"to summer time": {
			time.Date(2027, time.March, 28, 3, 0, 0, 0, time.UTC),
			time.Date(2027, time.March, 28, 6, 5, 0, 0, time.UTC),
		},
		"to winter time": {
			time.Date(2026, time.October, 25, 3, 0, 0, 0, time.UTC),
			time.Date(2026, time.October, 25, 7, 5, 0, 0, time.UTC),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			older := &weather.Taf{IssuedAtUTC: tc.fetched.Add(-24 * time.Hour)}

			due, ok := station.NextTafDue(older, tc.fetched, 50*time.Minute)

			require.True(t, ok)
			assert.Equal(t, tc.due, due)
		})
	}
}

// a copy of the TAF of 08:15 which is sent shortly before 11:15 starts where the old one did.
func TestStation_NextTafDueAfterAnEarlyTaf(t *testing.T) {
	t.Parallel()

	at := func(hour, minute int) time.Time {
		return time.Date(2026, time.December, 26, hour, minute, 0, 0, time.UTC)
	}
	station := issueStation([]string{"0815", "1115", "1415"}, nil)
	for name, tc := range map[string]struct {
		modifiers      []string
		validFrom, due time.Time
	}{
		"a late correction of the old one": {[]string{"COR"}, at(9, 0), at(12, 5)},
		"a copy of the old one":            {nil, at(9, 0), at(12, 5)},
		"a correction of the new one":      {[]string{"COR"}, at(12, 0), at(15, 5)},
		"the new one":                      {nil, at(12, 0), at(15, 5)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			taf := &weather.Taf{IssuedAtUTC: at(10, 50), ValidFromUTC: tc.validFrom, Modifiers: tc.modifiers}

			due, ok := station.NextTafDue(taf, at(10, 55), 50*time.Minute)

			require.True(t, ok)
			assert.Equal(t, tc.due, due)
		})
	}
}

// the forecast of 12:50 is overdue at 12:55, so the one of 12:15 is asked for again after the recheck time.
func TestAWCClient_TafCacheOfAnOverdueForecast(t *testing.T) {
	t.Parallel()

	// the forecast of the upstream double is the one of 12:15
	for name, tc := range map[string]struct {
		issues   []string
		requests int
	}{
		"overdue":     {issues: []string{"1215", "1250"}, requests: 2},
		"not overdue": {issues: []string{"1215", "1500"}, requests: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			upstream := &replacedUpstream{}
			clock := newCacheClock(0)
			client := replacedClient(upstream, clock)
			request := weather.FetchRequest{
				StationICAO: "LZA1", Kind: weather.FetchKindTaf, TafDelay: 5 * time.Minute,
				TafHours: &weather.TafHours{IssueUTC: dailyIssues(tc.issues...)},
			}
			fetch := func() {
				_, errs := client.FetchBatch(context.Background(), []weather.FetchRequest{request})
				require.NoError(t, errs[0])
			}

			fetch()
			// CacheRecheck of the double
			clock.Advance(2 * time.Minute)
			fetch()

			assert.Equal(t, tc.requests, upstream.requests())
		})
	}
}

// dailyIssues are issue times which apply on every day.
func dailyIssues(times ...string) []weather.TafIssue {
	var out []weather.TafIssue
	for _, at := range times {
		out = append(out, weather.TafIssue{At: at})
	}
	return out
}
