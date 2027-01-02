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

// offDayNotes are the reasons of the notes that no forecast is expected.
func offDayNotes(findings []briefing.Finding) []string {
	var out []string
	for _, f := range findings {
		if f.Kind == briefing.KindNote && *f.NoteID == briefing.NoteIDOffDayForecast {
			out = append(out, f.Reason)
		}
	}
	return out
}

func TestEvaluate_NotesTheNextExpectedForecast(t *testing.T) {
	t.Parallel()

	const friday = "TAF LZA1 251115Z 2512/2618 31006KT 9999 FEW040"
	const monday = "No forecast expected until 0515Z on 28 Dec."
	for name, tc := range map[string]struct {
		at   time.Time
		taf  string
		want []string
	}{
		"before an issue of a day with one": {utcTime(2026, time.December, 25, 5, 0), "", nil},
		"Friday after the last issue": {
			utcTime(2026, time.December, 25, 13, 0), friday, []string{monday},
		},
		"Saturday with the forecast of Friday": {atClock(9, 0), friday, []string{monday}},
		"Saturday without a forecast":          {atClock(9, 0), "", []string{monday}},
		"Sunday after the last time": {
			utcTime(2026, time.December, 27, 13, 0), "", nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			report := weekdayReport(t, tc.at, 30, tc.taf)
			report.TafFetched = true
			run := expiryRun{now: tc.at, etd: tc.at.Add(30 * time.Minute)}

			findings := run.findings(t, report)

			assert.Equal(t, tc.want, offDayNotes(findings))
			assert.Empty(t, overdueNotes(findings))
		})
	}
}

func TestEvaluate_TheNextForecastOfAnotherStation(t *testing.T) {
	t.Parallel()

	now := atClock(4, 0)
	st := validityStation("LZC5")
	require.NoError(t, json.Unmarshal(
		[]byte(`{"taf": {"issue_utc": [{"at": "0515", "days": "mon_fri"}, "0815"]}}`), &st.Hours))
	report := makeStationReport(t, st, weather.StationCategoryReference, 14, 90, 0, now, "",
		"TAF LZC5 252315Z 2600/2609 31006KT 9999 FEW040")

	findings := expiryRun{now: now, etd: now.Add(30 * time.Minute)}.findings(t, report)

	assert.Equal(t, []string{"No forecast expected from LZC5 (14 NM) until 0815Z."}, offDayNotes(findings))
	for _, f := range findings {
		if f.Kind == briefing.KindNote && *f.NoteID == briefing.NoteIDOffDayForecast {
			assert.Equal(t, "LZA1", f.Subject)
			assert.Equal(t, "LZC5", f.Values["station_icao"])
			assert.InDelta(t, 14.0, f.Values["distance_nm"], 0)
			assert.NotEmpty(t, f.InputIDs)
		}
	}
}

// the forecast of Monday covers the window, so that the gap names it.
func TestEvaluate_AForecastGapNamesTheNextOne(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	report := weekdayReport(t, now, 30, "")
	report.TafFetched = true
	etd := utcTime(2026, time.December, 28, 9, 0)

	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, report))

	require.NoError(t, err)
	item := ownTafItem(t, res)
	assert.Equal(t, briefing.InputStatusNotYetAvailable, item.Status)
	require.NotNil(t, item.ExpectedAt)
	assert.Equal(t, utcTime(2026, time.December, 28, 5, 15), item.ExpectedAt.UTC())
	assert.Equal(t, []string{"No forecast expected until 0515Z on 28 Dec."}, offDayNotes(res.Findings))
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

// the summary names the failed request, and the note would suggest that nothing is to retry.
func TestEvaluate_NoNextForecastOfAFailedRequest(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	for name, tc := range map[string]struct {
		taf     string
		failed  error
		carried bool
	}{
		"without a report":        {failed: weather.ErrUpstreamStatus},
		"an unusable answer":      {failed: weather.ErrStationMismatch},
		"with the carried report": {taf: "TAF LZA1 251115Z 2512/2618 31006KT 9999 FEW040", carried: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			report := weekdayReport(t, now, 30, tc.taf)
			report.TafFetched, report.TafFetchErr, report.TafCarried = true, tc.failed, tc.carried

			findings := expiryRun{now: now, etd: now.Add(30 * time.Minute)}.findings(t, report)

			assert.Empty(t, offDayNotes(findings))
		})
	}
}

// the summary calls the TAF failed, and the note would suggest that nothing is to retry.
func TestEvaluate_NoNextForecastWithAnUnusableAnswer(t *testing.T) {
	t.Parallel()

	now := atClock(9, 0)
	// not valid yet, so that the one before it is asked for
	const newer = "TAF LZA1 260855Z 2612/2618 31006KT 9999 FEW040"
	_, garbled := weather.SelectLatestTaf("TAF LZA1 ?????? GARBLED", now)
	require.Error(t, garbled)
	for name, tc := range map[string]struct {
		taf      string
		parseErr error
		replaced *briefing.TafReport
	}{
		"a garbled body":             {parseErr: garbled},
		"issued in the future":       {taf: "TAF LZA1 261100Z 2612/2618 31006KT 9999 FEW040"},
		"dates which cannot be":      {taf: "TAF LZA1 2609/2618 31006KT 9999 FEW040"},
		"the one before not fetched": {taf: newer, replaced: &briefing.TafReport{FetchErr: weather.ErrUpstreamStatus}},
		"the one before unreadable":  {taf: newer, replaced: &briefing.TafReport{ParseErr: garbled}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			report := weekdayReport(t, now, 30, tc.taf)
			report.TafFetched, report.TafParseErr, report.Replaced = true, tc.parseErr, tc.replaced

			findings := expiryRun{now: now, etd: now.Add(30 * time.Minute)}.findings(t, report)

			assert.Empty(t, offDayNotes(findings))
		})
	}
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
