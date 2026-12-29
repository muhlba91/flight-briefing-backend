package briefing_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

const clearTaf = "TAF LZA1 260800Z 2609/2712 31006KT CAVOK"

func afterWindowNotes(res briefing.EvalResult) []briefing.Finding {
	return slices.DeleteFunc(slices.Clone(res.Findings), func(f briefing.Finding) bool {
		return f.NoteID == nil || *f.NoteID != briefing.NoteIDAfterWindowHazard
	})
}

// assertSameRatings checks that no check of res differs from the one of want.
func assertSameRatings(t *testing.T, want, res briefing.EvalResult) {
	t.Helper()
	assert.Equal(t, want.Overall, res.Overall)
	for _, check := range want.Findings {
		if check.CheckCode == nil {
			continue
		}
		got := findCheck(t, res.Findings, "LZA1", *check.CheckCode)
		assert.Equal(t, *check.Rating, *got.Rating, *check.CheckCode)
		assert.Equal(t, check.StaleAt, got.StaleAt, *check.CheckCode)
		assert.Len(t, got.InputIDs, len(check.InputIDs), *check.CheckCode)
	}
}

func TestEvaluate_HazardsWithoutARatingShortlyAfterTheWindowAreNoted(t *testing.T) {
	t.Parallel()

	for change, want := range map[string]string{
		"TEMPO 2611/2613 +FC":                      "funnel cloud (+FC)",
		"TEMPO 2611/2613 SHGR":                     "hail (SHGR)",
		"PROB30 2611/2613 SQ VA":                   "squalls (SQ), volcanic ash (VA)",
		"TEMPO 2611/2613 FZFG":                     "fog (FZFG)",
		"BECMG 2611/2612 FG":                       "fog (FG)",
		"BECMG 2611/2612 8000 BCFG":                "",
		"TEMPO 2611/2613 MIFG":                     "",
		"TEMPO 2611/2613 VCFG":                     "",
		"TEMPO 2611/2613 0400 FG":                  "",
		"TEMPO 2611/2613 31006KT WS020/24045KT GR": "hail (GR), wind shear (WS020/24045KT)",
	} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()

			// the window ends at 1040Z, 20 min before the change
			etd := atClock(9, 40)
			res := evaluateAfterWindow(t, etd, clearTaf+" "+change)

			notes := afterWindowNotes(res)
			if want == "" {
				assert.Empty(t, notes)
				return
			}
			require.Len(t, notes, 1)
			note := notes[0]
			assert.Equal(t, briefing.KindNote, note.Kind)
			assert.Nil(t, note.Rating)
			assert.Nil(t, note.StaleAt)
			assert.Equal(t, "LZA1", note.Subject)
			assert.Equal(t,
				"Shortly after your window: "+want+". From LZA1 TAF, 0800Z. Not part of the rating.", note.Reason)
			assert.Equal(t, "LZA1", note.Values["station_icao"])
			assert.Equal(t, "2026-12-26T08:00:00Z", note.Values["issued_at_utc"])
			assert.Len(t, note.InputIDs, 1)
			assertSameRatings(t, evaluateAfterWindow(t, etd, clearTaf), res)

			// 31 min before the change
			assert.Empty(t, afterWindowNotes(evaluateAfterWindow(t, atClock(9, 29), clearTaf+" "+change)))
		})
	}
}

func TestEvaluate_HazardsOfMetarTrendsShortlyAfterTheWindowAreNoted(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 10, 5), atClock(10, 0)
	const metar = "METAR LZA1 261000Z 31006KT CAVOK 10/02 Q1013"
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, reportsAt(t, now, metar+" TEMPO FM1120 +FC", clearTaf)))
	require.NoError(t, err)

	notes := afterWindowNotes(res)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0].Reason, "funnel cloud (+FC). From LZA1 METAR, 1000Z.")
}

func TestEvaluate_AHazardWhichTheWindowNamesIsNotNotedAgain(t *testing.T) {
	t.Parallel()

	etd := atClock(9, 40)
	for name, taf := range map[string]string{
		"hail":                               clearTaf + " TEMPO 2610/2611 GR TEMPO 2611/2613 SHGR",
		"fog with a visibility":              clearTaf + " TEMPO 2610/2611 0400 FG TEMPO 2611/2613 FZFG",
		"hazard of the forecast which lasts": "TAF LZA1 260800Z 2609/2712 31006KT 9999 SQ FEW040",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, afterWindowNotes(evaluateAfterWindow(t, etd, taf)))
		})
	}
}

func TestEvaluate_FogAfterTheWindowIsNotedUnlessTheWindowFogLowersTheVisibility(t *testing.T) {
	t.Parallel()

	const fog = "31006KT 8000 BCFG FEW040"
	res := evaluateHazards(t, atClock(9, 40),
		"METAR LZA1 260900Z "+fog+" 10/02 Q1013", "TAF LZA1 260800Z 2609/2712 "+fog+" TEMPO 2611/2613 FZFG")

	notes := afterWindowNotes(res)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0].Reason, "fog (FZFG)")
}

func TestEvaluate_FogWithALowVisibilityAfterTheWindowStaysAmberWithoutANote(t *testing.T) {
	t.Parallel()

	res := evaluateAfterWindow(t, atClock(9, 40), clearTaf+" TEMPO 2611/2613 0400 FG")

	assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
	assert.Empty(t, afterWindowNotes(res))
}
