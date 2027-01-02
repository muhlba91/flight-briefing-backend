package briefing_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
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
