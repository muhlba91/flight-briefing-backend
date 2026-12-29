package briefing_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func latestReportNotes(res briefing.EvalResult) []briefing.Finding {
	return slices.DeleteFunc(slices.Clone(res.Findings), func(f briefing.Finding) bool {
		return f.NoteID == nil || *f.NoteID != briefing.NoteIDLatestReport
	})
}

// evaluateLatestReport evaluates a quick check 6 h ahead, for which the METAR is context only.
func evaluateLatestReport(t *testing.T, metar string) briefing.EvalResult {
	t.Helper()
	now := utcTime(2026, time.December, 26, 9, 15)
	etd := utcTime(2026, time.December, 26, 15, 15)
	taf := "TAF LZA1 260800Z 2609/2718 31006KT 9999 FEW040"
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, reportsAt(t, now, metar, taf)))
	require.NoError(t, err)
	return res
}

func TestEvaluate_RedConditionsOfAContextMetarAreNoted(t *testing.T) {
	t.Parallel()

	const head = "METAR LZA1 260850Z "
	calm := evaluateLatestReport(t, head+"31006KT 9999 FEW040 10/02 Q1013")
	assert.Empty(t, latestReportNotes(calm))

	for metar, want := range map[string]string{
		"31006KT 0300 FG OVC002 02/02 Q1013":   "Fog, ceiling 200 ft",
		"31006KT 0900 -SN FEW040 M01/M02 Q999": "Visibility 0.9 km",
		"31006KT 2500 -SN VCFG M01/M02 Q999":   "Visibility 2.5 km",
		"31006KT 3000 HZ MIFG 02/02 Q1013":     "Visibility 3.0 km",
		"31006KT 9999 TS FEW040CB 10/02 Q1013": "Thunderstorm",
		"31006KT 9999 FEW040CB 10/02 Q1013":    "CB",
		"31006KT 9999 FZRA FEW040 00/00 Q1013": "Freezing precipitation",
		"31030KT 9999 FEW040 10/02 Q1013":      "Surface wind over the red limit",
		"31006KT 9999 GR FEW040 10/02 Q1013":   "GR",
		"31006KT 9999 +FC FEW040 10/02 Q1013":  "+FC",
		"31006KT 9999 FEW040 10/02 Q1013 RETS": "RETS",
	} {
		t.Run(metar, func(t *testing.T) {
			t.Parallel()

			res := evaluateLatestReport(t, head+metar)

			notes := latestReportNotes(res)
			require.Len(t, notes, 1, metar)
			note := notes[0]
			assert.Equal(t, briefing.KindNote, note.Kind)
			assert.Nil(t, note.Rating)
			assert.Nil(t, note.StaleAt)
			assert.Equal(t, "LZA1", note.Subject)
			assert.Contains(t, note.Reason, "Latest report from LZA1, 0850Z. "+want, metar)
			assert.Contains(t, note.Reason, ". Not part of the rating.", metar)
			assert.Equal(t, "LZA1", note.Values["station_icao"])
			assert.Equal(t, "2026-12-26T08:50:00Z", note.Values["issued_at_utc"])
			assert.Len(t, note.InputIDs, 1)
			assert.Equal(t, calm.Overall, res.Overall, metar)
			for _, check := range calm.Findings {
				if check.CheckCode != nil {
					got := findCheck(t, res.Findings, "LZA1", *check.CheckCode)
					assert.Equal(t, *check.Rating, *got.Rating, "%s %s", metar, *check.CheckCode)
				}
			}
		})
	}
}

func TestEvaluate_HazardsOfAStaleOwnMetarAreListed(t *testing.T) {
	t.Parallel()

	for metar, want := range map[string]string{
		"31006KT 9999 TSRA FEW040 10/02 Q1013": "LZA1 METAR 95 min old, reported TSRA",
		"31006KT 0300 FG OVC002 02/02 Q1013":   "LZA1 METAR 95 min old, reported 0300 FG OVC002",
		"31030KT 9999 GR FEW040CB 10/02 Q1013": "LZA1 METAR 95 min old, reported 31030KT GR FEW040CB",
		"31006KT 9999 FEW040 10/02 Q1013":      "LZA1 METAR",
		"31006KT 9999 //////CB 10/02 Q1013":    "LZA1 METAR 95 min old, reported //////CB",
		"///30KT 9999 FEW040 10/02 Q1013":      "LZA1 METAR 95 min old, reported ///30KT",
		"VRB30KT 9999 FEW040 10/02 Q1013":      "LZA1 METAR 95 min old, reported VRB30KT",
		"240//G48KT 9999 FEW040 10/02 Q1013":   "LZA1 METAR 95 min old, reported 240//G48KT",
		"31030KT 000V360 9999 10/02 Q1013":     "LZA1 METAR 95 min old, reported 31030KT 000V360",
	} {
		t.Run(metar, func(t *testing.T) {
			t.Parallel()

			res := evaluateLatestReport(t, "METAR LZA1 260740Z "+metar)

			assert.Contains(t, notCheckedText(res), want, metar)
			assert.Empty(t, latestReportNotes(res), metar)
		})
	}
}

func TestEvaluate_AnAdjustedCeilingOfANoteIsNotBelowZero(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 15, 15)
	lower := ownStation()
	lower.ICAO, lower.ElevationFt = "LZA9", primaryFieldRef().ElevationFt-600
	metar := "METAR LZA9 260850Z 31006KT 9999 OVC002 02/02 Q1013"
	report := makeStationReport(t, lower, weather.StationCategoryReference, 8, 90, -600, now, metar, "")

	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, tafReport(now, calmTaf), report))
	require.NoError(t, err)

	notes := latestReportNotes(res)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0].Reason, "Ceiling 0 ft. ")
}
