package briefing_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// weekdayReport is the own station, which issues from Monday to Friday. 25 December 2026 is a Friday.
func weekdayReport(t *testing.T, fetched time.Time, validityH int, taf string) briefing.StationReportInput {
	t.Helper()
	st := validityStation("LZA1")
	require.NoError(t, json.Unmarshal(
		[]byte(`{"taf": {"issue_utc": [{"at": "0515", "days": "mon_fri"}, {"at": "1115", "days": "mon_fri"}]}}`),
		&st.Hours,
	))
	st.TafValidityH = new(validityH)
	return makeStationReport(t, st, weather.StationCategoryOwn, 0, 0, 0, fetched, "", taf)
}

// over Easter the forecast after the one of Good Friday is due on Tuesday.
func TestEvaluate_NextForecastIsDueAfterEaster(t *testing.T) {
	t.Parallel()

	now := utcTime(2027, time.March, 26, 13, 0)
	run := expiryRun{role: briefing.RoleDestination, now: now, etd: now.Add(30 * time.Minute)}
	report := weekdayReport(t, now, 30, "TAF LZA1 261115Z 2612/2718 31006KT 9999 FEW040")
	report.Selected.Station.Country = "AT"
	require.NoError(t, json.Unmarshal(
		[]byte(`{"taf": {"issue_utc": [{"at": "1115", "days": "mon_fri", "public_holidays": false}]}}`),
		&report.Selected.Station.Hours,
	))

	findings := run.findings(t, report)

	requireEnd(t, findings, utcTime(2027, time.March, 27, 18, 0))
	for _, code := range forecastChecks() {
		assert.Equal(t, "2027-03-30T12:05:00Z", findCheck(t, findings, "LZA1", code).Values["next_forecast_due_utc"])
	}
}

// ownTafItem is the entry of the missing TAF of the aerodrome.
func ownTafItem(t *testing.T, res briefing.EvalResult) briefing.InputsStatusMissingItem {
	t.Helper()
	for _, item := range res.InputsStatus.MissingInputs {
		if item.Subject == "LZA1" && item.Source == "taf" {
			return item
		}
	}
	require.Fail(t, "no missing TAF")
	return briefing.InputsStatusMissingItem{}
}

// the TAF is valid until Saturday 18:00, and the next one is due on Monday.
func TestEvaluate_RatingEndsWithTheForecastOverAWeekend(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 25, 13, 0)
	run := expiryRun{role: briefing.RoleDestination, now: now, etd: now.Add(30 * time.Minute)}
	report := weekdayReport(t, now, 30, "TAF LZA1 251115Z 2512/2618 31006KT 9999 FEW040")

	findings := run.findings(t, report)

	requireEnd(t, findings, utcTime(2026, time.December, 26, 18, 0))
	assert.Empty(t, overdueNotes(findings))
}

func TestEvaluate_AForecastGapOnADayWithoutIssue(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	report := weekdayReport(t, now, 9, "")
	report.TafFetched = true

	res, err := evaluateChecked(t, quickCheckAt(t, now, now.Add(time.Hour), report))

	require.NoError(t, err)
	item := ownTafItem(t, res)
	assert.Equal(t, briefing.InputStatusMissing, item.Status, "the issue of Monday cannot cover Saturday")
	assert.Nil(t, item.ExpectedAt)
}

func TestMapSeedStations_TakesTheCountry(t *testing.T) {
	t.Parallel()

	stations := briefing.MapSeedStationsForTest(slog.New(slog.DiscardHandler),
		[]sqlc.ReferenceStation{{Icao: "LZA1", Country: "AT"}})

	assert.Equal(t, "AT", stations[0].Country)
}

// hours which cannot be read leave their issue times out, which ends ratings later.
func TestMapSeedStations_LogsUnreadableHours(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	stations := briefing.MapSeedStationsForTest(slog.New(slog.NewTextHandler(&logged, nil)),
		[]sqlc.ReferenceStation{{Icao: "LZA1", Hours: []byte(`{"taf": {"issue_utc": [815]}}`)}})

	assert.Contains(t, logged.String(), "failed to read station hours")
	assert.Contains(t, logged.String(), "station=LZA1")
	assert.False(t, stations[0].HasTafIssueTimes(atClock(9, 0)))
}

// the TAF of the other station is neither rated nor missed while the own one covers the window.
func TestEvaluate_NoNextForecastOfAStationWhichNoCheckNeeds(t *testing.T) {
	t.Parallel()

	now := atClock(4, 0)
	own := expiryReport(t, now, "", "TAF LZA1 260315Z 2604/2613 31006KT 9999 FEW040")
	st := validityStation("LZC5")
	require.NoError(t, json.Unmarshal(
		[]byte(`{"taf": {"issue_utc": [{"at": "0515", "days": "mon_fri"}, "0815"]}}`), &st.Hours))
	other := makeStationReport(t, st, weather.StationCategoryReference, 14, 90, 0, now, "",
		"TAF LZC5 252315Z 2600/2609 31006KT 9999 FEW040")

	findings := expiryRun{now: now, etd: now.Add(30 * time.Minute)}.findings(t, own, other)

	assert.Empty(t, offDayNotes(findings))
}

type requestRecorder struct {
	requests []weather.FetchRequest
}

func (r *requestRecorder) FetchBatch(
	_ context.Context,
	requests []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	r.requests = requests
	errs := make([]error, len(requests))
	for i := range errs {
		errs[i] = context.Canceled
	}
	return make([]weather.FetchResult, len(requests)), errs
}

// the cache of a TAF needs the country for the holidays of the station.
func TestFetchAndParseStations_RequestsTheCountry(t *testing.T) {
	t.Parallel()

	recorder := &requestRecorder{}
	loaded, err := rules.Load()
	require.NoError(t, err)
	service := briefing.NewService(nil, loaded, recorder, nil, "", nil)
	station := weather.Station{ICAO: "LZA1", Country: "AT", Reports: []string{"taf"}}

	briefing.FetchAndParseStationsForTest(context.Background(), service,
		[]weather.SelectedStation{{Station: station}}, atClock(9, 0), nil)

	require.Len(t, recorder.requests, 1)
	assert.Equal(t, "AT", recorder.requests[0].Country)
}
