package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// the routine TAFs before the one of 11:15.
const (
	routine0815 = "TAF LZA1 260815Z 2609/2618 31006KT 9999 FEW040"
	routine0515 = "TAF LZA1 260515Z 2606/2615 31006KT 9999 FEW040"
)

// overdueReport is the own TAF of a station with listed issue times and a validity of 9 hours.
func overdueReport(t *testing.T, fetched time.Time, taf string) briefing.StationReportInput {
	t.Helper()
	report := expiryReport(t, fetched, "", taf)
	report.Selected.Station.TafValidityH = new(9)
	return report
}

func overdueNotes(findings []briefing.Finding) []briefing.Finding {
	var out []briefing.Finding
	for _, f := range findings {
		if f.Kind == briefing.KindNote && *f.NoteID == briefing.NoteIDOverdueForecast {
			out = append(out, f)
		}
	}
	return out
}

// requireOverdue checks the notes of a briefing whose TAF was evaluated and fetched at a time.
func requireOverdue(t *testing.T, at time.Time, report briefing.StationReportInput, want ...string) []briefing.Finding {
	t.Helper()
	run := expiryRun{role: briefing.RoleDestination, now: at, etd: at.Add(30 * time.Minute)}
	findings := run.findings(t, report)
	var got []string
	for _, note := range overdueNotes(findings) {
		got = append(got, note.Reason)
	}
	assert.Equal(t, want, got)
	return findings
}

// the forecast of 11:15 is due at 12:05.
func TestEvaluate_NotesAnOverdueForecast(t *testing.T) {
	t.Parallel()

	before := requireOverdue(t, atClock(12, 4), overdueReport(t, atClock(12, 4), routine0815))
	requireEnd(t, before, atClock(12, 5))

	after := requireOverdue(t, atClock(12, 6), overdueReport(t, atClock(12, 6), routine0815),
		"The 1115Z forecast is overdue.")
	requireEnd(t, after, atClock(15, 5))
	assert.Equal(t, findCheck(t, before, "LZA1", rules.CheckCeiling).Rating,
		findCheck(t, after, "LZA1", rules.CheckCeiling).Rating)
	note := overdueNotes(after)[0]
	assert.Equal(t, "LZA1", note.Subject)
	assert.Empty(t, note.Values)
	assert.NotEmpty(t, note.InputIDs)
}

func TestEvaluate_OverdueForecastHasArrived(t *testing.T) {
	t.Parallel()

	const overdue = "The 1115Z forecast is overdue."
	for name, tc := range map[string]struct {
		at   time.Time
		taf  string
		want []string
	}{
		"routine": {at: atClock(12, 10), taf: "TAF LZA1 261115Z 2612/2621 31006KT 9999 FEW040"},
		"routine sent late": {
			at: atClock(13, 30), taf: "TAF LZA1 261320Z 2612/2621 31006KT 9999 FEW040",
		},
		"routine sent early": {at: atClock(12, 10), taf: "TAF LZA1 261050Z 2612/2621 31006KT 9999 FEW040"},
		"copy of the one before, sent early": {
			at: atClock(12, 10), taf: "TAF LZA1 261050Z 2609/2618 31006KT 9999 FEW040",
			want: []string{overdue},
		},
		"mid-cycle amendment": {at: atClock(14, 35), taf: "TAF AMD LZA1 261430Z 2615/2621 31006KT 9999 FEW040"},
		"amendment of the forecast before": {
			at: atClock(12, 10), taf: "TAF AMD LZA1 261130Z 2612/2615 31006KT 9999 FEW040",
			want: []string{overdue},
		},
		"amendment which starts before the routine one": {
			at: atClock(12, 10), taf: "TAF AMD LZA1 261130Z 2611/2621 31006KT 9999 FEW040",
			want: []string{overdue},
		},
		"correction of the forecast before": {
			at: atClock(12, 10), taf: "TAF COR LZA1 261130Z 2609/2618 31006KT 9999 FEW040",
			want: []string{overdue},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireOverdue(t, tc.at, overdueReport(t, tc.at, tc.taf), tc.want...)
		})
	}
	t.Run("without a validity length the start decides", func(t *testing.T) {
		t.Parallel()
		report := expiryReport(t, atClock(14, 35), "", "TAF AMD LZA1 261430Z 2615/2621 31006KT 9999 FEW040")
		requireOverdue(t, atClock(14, 35), report, overdue)
		report = expiryReport(t, atClock(12, 10), "", "TAF AMD LZA1 261130Z 2612/2615 31006KT 9999 FEW040")
		requireOverdue(t, atClock(12, 10), report)
	})
	t.Run("no note without listed issue times", func(t *testing.T) {
		t.Parallel()
		requireOverdue(t, atClock(12, 10), ownReport(t, atClock(12, 10), "", routine0515))
	})
}

func TestEvaluate_OverdueForecastOfAnotherStation(t *testing.T) {
	t.Parallel()

	now := atClock(12, 10)
	st := validityStation("LZC5")
	st.Hours.Taf = &weather.TafHours{IssueUTC: dailyIssues("0815", "1115")}
	report := makeStationReport(t, st, weather.StationCategoryReference, 14, 90, 0, now, "",
		"TAF LZC5 260815Z 2609/2618 31006KT 9999 FEW040")

	findings := requireOverdue(t, now, report, "The 1115Z forecast of LZC5 (14 NM) is overdue.")

	values := overdueNotes(findings)[0].Values
	assert.Equal(t, "LZC5", values["station_icao"])
	assert.InDelta(t, 14.0, values["distance_nm"], 0)
}

// the forecast of 17:15 of the day before is still missing shortly after midnight.
func TestEvaluate_AnOverdueForecastOfAnotherDayNamesIt(t *testing.T) {
	t.Parallel()

	at := utcTime(2026, time.December, 27, 0, 30)
	const afternoon = "TAF LZA1 261415Z 2615/2715 31006KT 9999 FEW040"
	requireOverdue(t, at, overdueReport(t, at, afternoon), "The 1715Z forecast on 26 Dec is overdue.")

	st := validityStation("LZC5")
	st.Hours.Taf = &weather.TafHours{IssueUTC: dailyIssues("1415", "1715")}
	report := makeStationReport(t, st, weather.StationCategoryReference, 14, 90, 0, at, "",
		"TAF LZC5 261415Z 2615/2715 31006KT 9999 FEW040")
	requireOverdue(t, at, report, "The 1715Z forecast of LZC5 (14 NM) on 26 Dec is overdue.")
}

// the date is compared with the evaluation, not with the fetch of the carried TAF on the day of the issue.
func TestEvaluate_ACarriedForecastIsOverdueAcrossMidnight(t *testing.T) {
	t.Parallel()

	fetched, now := utcTime(2026, time.December, 26, 18, 30), utcTime(2026, time.December, 27, 0, 30)
	report := overdueReport(t, fetched, "TAF LZA1 261415Z 2615/2715 31006KT 9999 FEW040")
	report.TafCarried = true

	requireOverdue(t, now, report, "The 1715Z forecast on 26 Dec is overdue.")
}

// a carried TAF says nothing about what was published after it was fetched.
func TestEvaluate_ACarriedForecastIsOverdueAsOfItsFetch(t *testing.T) {
	t.Parallel()

	report := overdueReport(t, atClock(11, 0), routine0815)
	report.TafCarried = true
	requireOverdue(t, atClock(12, 10), report)
}

// an amendment of 11:00 which starts with the forecast of 11:15 but ends before it would does not end the wait for it.
func TestEvaluate_AnEarlyEndingAmendmentIsNotTheNextForecast(t *testing.T) {
	t.Parallel()

	findings := requireOverdue(t, atClock(11, 10),
		overdueReport(t, atClock(11, 10), "TAF AMD LZA1 261100Z 2612/2615 31006KT 9999 FEW040"),
		"The 0815Z forecast is overdue.")

	requireEnd(t, findings, atClock(12, 5))
}
