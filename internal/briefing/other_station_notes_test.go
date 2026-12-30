package briefing_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// noteOf is the one note of its kind.
func noteOf(t *testing.T, res briefing.EvalResult, noteID string) briefing.Finding {
	t.Helper()
	notes := notesOf(res, noteID)
	require.Len(t, notes, 1, noteID)
	return notes[0]
}

// besideOwn evaluates another station beside the calm own METAR and TAF.
func besideOwn(t *testing.T, category, metar, taf string) briefing.EvalResult {
	t.Helper()
	return evaluateDeparting(t, reportsAt(t, atClock(9, 15), calmMetar, calmTaf),
		neighbourReport(t, category, metar, taf))
}

func TestEvaluate_TheNoteOfAnotherStationNamesItsDistanceAndConditions(t *testing.T) {
	t.Parallel()

	res := besideOwn(t, weather.StationCategoryReference,
		neighbourHead+"31006KT 0300 FZFG FEW040 02/02 Q1013", "")

	note := noteOf(t, res, briefing.NoteIDOtherStationReport)
	assert.Equal(t,
		"Report of LZT2 (8 NM), 0900Z: Freezing fog, temp/dewpoint spread 0.0 C. Not part of the rating.",
		note.Reason)
	assert.Equal(t, map[string]any{
		"station_icao": "LZT2", "distance_nm": 8.0, "elev_diff_ft": 30, "issued_at_utc": "2026-12-26T09:00:00Z",
		"conditions": []string{"Freezing fog", "Temp/dewpoint spread 0.0 C"},
	}, note.Values)
}

func TestEvaluate_HazardsInANoteSayThatOnlyTheyCount(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		metar, taf string
		noteID     string
		want       string
	}{
		"METAR": {
			neighbourHead + "31006KT 0300 TSRA FEW040CB 10/02 Q1013", "", briefing.NoteIDOtherStationReport,
			"Report of LZT2 (8 NM), 0900Z: Thunderstorm, visibility 0.3 km. Only hazards count.",
		},
		"METAR hail alone": {
			neighbourHead + "31006KT 9999 GR FEW040", "", briefing.NoteIDOtherStationReport,
			"Report of LZT2 (8 NM), 0900Z: GR. Only hazards count.",
		},
		"METAR recent": {
			neighbourHead + "31006KT 9999 FEW040 RETS", "", briefing.NoteIDOtherStationReport,
			"Report of LZT2 (8 NM), 0900Z: RETS. Only hazards count.",
		},
		"TAF": {
			"", otherTaf + "31006KT 9999 FZRA FEW040", briefing.NoteIDOtherStationForecast,
			"Forecast of LZT2 (8 NM), issued 0800Z: Freezing precipitation. Only hazards count.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, weather.StationCategoryReference, tc.metar, tc.taf)

			assert.Equal(t, tc.want, noteOf(t, res, tc.noteID).Reason, name)
		})
	}
}

func TestEvaluate_TwoTafsOfAStationAreOneNoteWithTheLaterIssueTime(t *testing.T) {
	t.Parallel()

	first := neighbourReport(t, weather.StationCategoryReference, "",
		"TAF LZT2 260800Z 2609/2610 31006KT 0300 FG")
	second := neighbourReport(t, weather.StationCategoryReference, "",
		"TAF LZT2 260900Z 2610/2712 31006KT 9999 OVC002")

	res := evaluateDeparting(t, reportsAt(t, atClock(9, 15), calmMetar, calmTaf), first, second)

	note := noteOf(t, res, briefing.NoteIDOtherStationForecast)
	assert.Contains(t, note.Reason, "issued 0900Z: ")
	assert.Contains(t, note.Reason, "Fog")
	assert.Contains(t, note.Reason, "eiling 200 ft")
	assert.Len(t, note.InputIDs, 2)
}

func TestEvaluate_ADistantProxyIsNotedForDangerousWeatherOnly(t *testing.T) {
	t.Parallel()

	const low = "31030KT 0300 FG OVC002 02/02 Q1013 ABCDEF"
	proxy := weather.StationCategoryDistantProxy
	quiet := besideOwn(t, proxy, neighbourHead+low, otherTaf+low)
	assert.Empty(t, notesOf(quiet, briefing.NoteIDOtherStationReport))
	assert.Empty(t, notesOf(quiet, briefing.NoteIDOtherStationForecast))

	hail := besideOwn(t, proxy, neighbourHead+"31030KT 0300 GR OVC002 WS R29", otherTaf+"31006KT 0300 GR OVC002")
	assert.Equal(t, "Report of LZT2 (8 NM), 0900Z: GR. Only hazards count.",
		noteOf(t, hail, briefing.NoteIDOtherStationReport).Reason)
	assert.Equal(t, "Forecast of LZT2 (8 NM), issued 0800Z: GR. Only hazards count.",
		noteOf(t, hail, briefing.NoteIDOtherStationForecast).Reason)
}

func TestEvaluate_AnIgnoredDistantProxyMetarIsNotedForDangerousWeatherOnly(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		groups string
		want   string
	}{
		"low cloud": {"31030KT 0300 FG OVC002", ""},
		"storm": {
			"31030KT 0300 TSRA OVC002",
			"Report of LZT2 (8 NM), 0900Z: Thunderstorm. Not part of the rating.",
		},
		"hail in a trend": {
			calmGroups + " TEMPO GR", "Report of LZT2 (8 NM), 0900Z: GR. Not part of the rating.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := quickCheckAt(t, now, atClock(10, 0), reportsAt(t, now, calmMetar, calmTaf),
				neighbourReport(t, weather.StationCategoryDistantProxy, neighbourHead+tc.groups, ""))
			in.Aerodromes[0].Role = briefing.RoleDestination
			res, err := evaluateChecked(t, in)
			require.NoError(t, err)

			assert.Empty(t, notesOf(res, briefing.NoteIDLatestReport), name)
			if tc.want == "" {
				assert.Empty(t, notesOf(res, briefing.NoteIDOtherStationReport), name)
				return
			}
			assert.Equal(t, tc.want, noteOf(t, res, briefing.NoteIDOtherStationReport).Reason, name)
		})
	}
}

func TestEvaluate_TheLatestReportOfAnotherStationNamesItsDistance(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		category string
		groups   string
		want     string
	}{
		"reference": {
			weather.StationCategoryReference, "31006KT 0300 FG FEW040",
			"Latest report from LZT2 (8 NM), 0900Z. Fog. Not part of the rating.",
		},
		"clear distant proxy": {weather.StationCategoryDistantProxy, "31006KT 0300 FG FEW040", ""},
		"distant proxy with hail": {
			weather.StationCategoryDistantProxy, "31006KT 0300 FG GR WS R29",
			"Latest report from LZT2 (8 NM), 0900Z. GR. Not part of the rating.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(14, 0), reportsAt(t, now, calmMetar, calmTaf),
				neighbourReport(t, tc.category, neighbourHead+tc.groups, "")))
			require.NoError(t, err)

			if tc.want == "" {
				assert.Empty(t, notesOf(res, briefing.NoteIDLatestReport), name)
				return
			}
			note := noteOf(t, res, briefing.NoteIDLatestReport)
			assert.Equal(t, tc.want, note.Reason, name)
			assert.InDelta(t, 8.0, note.Values["distance_nm"], 1e-9, name)
		})
	}
}

func TestEvaluate_TheAfterWindowNoteNamesTheDistanceOfAnotherStation(t *testing.T) {
	t.Parallel()

	res := besideOwn(t, weather.StationCategoryReference, "", otherTaf+"31006KT 9999 FEW040 TEMPO 2611/2612 GR")

	note := noteOf(t, res, briefing.NoteIDAfterWindowHazard)
	assert.Contains(t, note.Reason, "From LZT2 TAF (8 NM), 0800Z.")
	// what lies only after the window neither rates nor bars green
	assert.Equal(t, "Forecast of LZT2 (8 NM), issued 0800Z: after the window: GR. Not part of the rating.",
		noteOf(t, res, briefing.NoteIDOtherStationForecast).Reason)
	assert.InDelta(t, 8.0, note.Values["distance_nm"], 1e-9)
}

func TestEvaluate_AnUnreadablePartOfAnotherStationSetsNoCapOnTheOwnSpread(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ metar, taf string }{
		"METAR": {neighbourHead + calmGroups + " ABCDEF", ""},
		"TAF":   {"", otherTaf + "31006KT 9999 FEW040 ABCDEF"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := besideOwn(t, weather.StationCategoryReference, tc.metar, tc.taf)

			assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckDewpointSpread), name)
			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
		})
	}
}
