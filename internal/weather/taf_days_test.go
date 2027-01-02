package weather_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	issuesMonFri = `{"issue_utc": [{"at": "0815", "days": "mon_fri"}]}`
	dueDelay     = 50 * time.Minute
)

// storedStation is a station with TAF hours as they are stored.
func storedStation(t *testing.T, taf string) weather.Station {
	t.Helper()
	var hours weather.StationHours
	require.NoError(t, json.Unmarshal([]byte(`{"taf": `+taf+`}`), &hours))
	return weather.Station{ICAO: "LZA1", Hours: hours}
}

// decemberTime is a time of December 2026, whose 25th is a Friday.
func decemberTime(day, hour, minute int) time.Time {
	return time.Date(2026, time.December, day, hour, minute, 0, 0, time.UTC)
}

// routineTaf is the forecast of an issue of December 2026.
func routineTaf(day, hour, minute int) *weather.Taf {
	issued := decemberTime(day, hour, minute)
	return &weather.Taf{IssuedAtUTC: issued, ValidFromUTC: weather.TafValidityStart(issued)}
}

func TestStation_NextTafDueSkipsDaysWithoutIssue(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		taf     string
		fetched time.Time
		due     time.Time
	}{
		"over a weekend": {issuesMonFri, decemberTime(25, 12, 0), decemberTime(28, 9, 5)},
		"another time applies on Saturday": {
			`{"issue_utc": [{"at": "0515", "days": "mon_fri"}, "0815"]}`,
			decemberTime(25, 12, 0), decemberTime(26, 9, 5),
		},
		// Friday in UTC, Saturday in Vienna
		"the day of the issue in UTC": {
			`{"issue_utc": [{"at": "2315", "days": "mon_fri"}]}`,
			decemberTime(25, 12, 0), decemberTime(26, 0, 5),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			due, ok := storedStation(t, tc.taf).NextTafDue(routineTaf(25, 8, 15), tc.fetched, dueDelay)

			require.True(t, ok)
			assert.Equal(t, tc.due, due)
		})
	}
}

func TestStation_NoOverdueForecastForADayWithoutIssue(t *testing.T) {
	t.Parallel()

	station := storedStation(t, issuesMonFri)

	_, overdue := station.OverdueTafIssue(routineTaf(25, 8, 15), decemberTime(27, 12, 0), dueDelay)
	assert.False(t, overdue, "Friday has arrived")

	issue, overdue := station.OverdueTafIssue(routineTaf(24, 8, 15), decemberTime(28, 4, 0), dueDelay)
	assert.True(t, overdue, "Friday is still missing on Monday")
	assert.Equal(t, decemberTime(25, 8, 15), issue)
}

func TestTafHours_ReadsAndWritesIssues(t *testing.T) {
	t.Parallel()

	const stored = `{"issue_utc":["0515",{"at":"0815","days":"mon_fri"}]}`

	written, err := json.Marshal(storedStation(t, stored).Hours.Taf)

	require.NoError(t, err)
	assert.JSONEq(t, stored, string(written))
}
