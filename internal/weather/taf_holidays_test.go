package weather_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const issuesNotOnHolidays = `{"issue_utc": [{"at": "0815", "public_holidays": false}]}`

func countryStation(t *testing.T, country, taf string) weather.Station {
	t.Helper()
	station := storedStation(t, taf)
	station.Country = country
	return station
}

func januaryTime(day, hour, minute int) time.Time {
	return time.Date(2027, time.January, day, hour, minute, 0, 0, time.UTC)
}

// 6 January is a public holiday in Austria and none in Hungary.
func TestStation_NextTafDueSkipsPublicHolidays(t *testing.T) {
	t.Parallel()

	// Good Friday is a working day in Austria, Easter Monday a holiday
	goodFriday := time.Date(2027, time.March, 26, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		country, taf string
		fetched, due time.Time
	}{
		"a holiday of the country": {"AT", issuesNotOnHolidays, januaryTime(5, 12, 0), januaryTime(7, 9, 5)},
		"none in another country":  {"HU", issuesNotOnHolidays, januaryTime(5, 12, 0), januaryTime(6, 9, 5)},
		"a country without a calendar": {
			"ZZ", issuesNotOnHolidays, januaryTime(5, 12, 0), januaryTime(6, 9, 5),
		},
		"an issue which applies on holidays": {
			"AT", `{"issue_utc": ["0815"]}`, januaryTime(5, 12, 0), januaryTime(6, 9, 5),
		},
		"over Easter": {
			"AT", `{"issue_utc": [{"at": "0815", "days": "mon_fri", "public_holidays": false}]}`,
			goodFriday, time.Date(2027, time.March, 30, 9, 5, 0, 0, time.UTC),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			newest := &weather.Taf{IssuedAtUTC: tc.fetched.Add(-4 * time.Hour)}

			due, ok := countryStation(t, tc.country, tc.taf).NextTafDue(newest, tc.fetched, dueDelay)

			require.True(t, ok)
			assert.Equal(t, tc.due, due)
		})
	}
}

// 2315Z is the next day in Vienna, and 6 January 2027 is a Wednesday and a public holiday.
func TestStation_NextTafDueJudgesTheUTCDateOfTheIssue(t *testing.T) {
	t.Parallel()

	const late = `{"issue_utc": [{"at": "2315", "days": "mon_fri", "public_holidays": false}]}`
	for name, tc := range map[string]struct{ fetched, due time.Time }{
		"the eve of a holiday": {januaryTime(5, 12, 0), januaryTime(6, 0, 5)},
		"the holiday itself":   {januaryTime(6, 12, 0), januaryTime(8, 0, 5)},
		"a Friday":             {januaryTime(8, 12, 0), januaryTime(9, 0, 5)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			newest := &weather.Taf{IssuedAtUTC: tc.fetched.Add(-4 * time.Hour)}

			due, ok := countryStation(t, "AT", late).NextTafDue(newest, tc.fetched, dueDelay)

			require.True(t, ok)
			assert.Equal(t, tc.due, due)
		})
	}
}

func TestStation_NoOverdueForecastOnAPublicHoliday(t *testing.T) {
	t.Parallel()

	newest := &weather.Taf{IssuedAtUTC: januaryTime(5, 8, 15), ValidFromUTC: januaryTime(5, 9, 0)}

	issue, overdue := countryStation(
		t,
		"AT",
		issuesNotOnHolidays,
	).OverdueTafIssue(newest, januaryTime(6, 12, 0), dueDelay)

	assert.False(t, overdue, "%s", issue)
}

func TestTafHours_ReadsAndWritesPublicHolidays(t *testing.T) {
	t.Parallel()

	written, err := json.Marshal(storedStation(t,
		`{"issue_utc":[{"at":"0515","public_holidays":true},{"at":"0815","public_holidays":false}]}`).Hours.Taf)

	require.NoError(t, err)
	assert.JSONEq(t, `{"issue_utc":["0515",{"at":"0815","public_holidays":false}]}`, string(written))
}

// the forecast of 12:50 is not issued on 25 December, so that of 12:15 stays cached.
func TestAWCClient_TafCacheDoesNotEndAtAHolidayIssue(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32
	upstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("TAF LZA1 251215Z 2513/2522 31006KT CAVOK"))
	})
	clock := newCacheClock(6 * 24 * time.Hour)
	cfg := scheduleConfig()
	cfg.Now = clock.Now
	cfg.HTTPClient = newTestHTTPClient(upstream, 5*time.Second)
	client := weather.NewAWCClient(cfg, nil)
	request := weather.FetchRequest{
		StationICAO: "LZA1", Kind: weather.FetchKindTaf, TafDelay: 20 * time.Minute, Country: "AT",
		TafHours: storedStation(t, `{"issue_utc": ["1215", {"at": "1250", "public_holidays": false}]}`).Hours.Taf,
	}
	fetch := func() {
		_, errs := client.FetchBatch(context.Background(), []weather.FetchRequest{request})
		require.NoError(t, errs[0])
	}

	fetch()
	clock.Advance(10 * time.Minute)
	fetch()

	assert.Equal(t, int32(1), requests.Load())
}

// the national holidays of 2027 as MM-DD, as the library lists them, which is the source of truth.
func TestIsPublicHoliday_NationalHolidaysOf2027(t *testing.T) {
	t.Parallel()

	for country, want := range map[string][]string{
		"AT": {
			"01-01", "01-06", "03-29", "05-01", "05-06", "05-17", "05-27", "08-15", "10-26", "11-01", "12-08",
			"12-25", "12-26",
		},
		"CH": {
			"01-01", "01-02", "01-06", "03-19", "03-26", "03-29", "05-01", "05-06", "05-17", "05-27", "08-01",
			"08-15", "12-08", "12-25", "12-26",
		},
		"CZ": {
			"01-01", "03-26", "03-29", "05-01", "05-08", "07-05", "07-06", "09-28", "10-28", "11-17", "12-24",
			"12-25", "12-26",
		},
		"DE": {"01-01", "03-26", "03-29", "05-01", "05-06", "05-17", "10-03", "12-25", "12-26"},
		// the law also has 24 December
		"HU": {
			"01-01", "03-15", "03-26", "03-29", "05-01", "05-17", "08-20", "10-23", "11-01", "12-25", "12-26",
		},
		"IT": {
			"01-01", "01-06", "03-29", "04-25", "05-01", "06-02", "08-15", "10-04", "11-01", "12-08", "12-25",
			"12-26",
		},
		"SI": {
			"01-01", "01-02", "02-08", "03-28", "03-29", "04-27", "05-01", "05-02", "05-16", "06-25", "08-15",
			"10-31", "11-01", "12-25", "12-26",
		},
		"SK": {
			"01-01", "01-06", "03-26", "03-29", "05-01", "05-08", "07-05", "08-29", "09-15", "11-01", "11-17",
			"12-24", "12-25", "12-26",
		},
	} {
		t.Run(country, func(t *testing.T) {
			t.Parallel()
			var got []string
			for day := januaryTime(1, 12, 0); day.Year() == 2027; day = day.AddDate(0, 0, 1) {
				if weather.IsPublicHolidayForTest(country, day) {
					got = append(got, day.Format("01-02"))
				}
			}

			assert.Equal(t, want, got)
		})
	}
}
