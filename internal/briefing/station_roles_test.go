package briefing_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	ownHead    = "METAR LZA1 260900Z "
	tafHead    = "METAR LZT1 260900Z "
	calmGroups = "31006KT 9999 FEW040 10/02 Q1013"
	calmMetar  = ownHead + calmGroups
)

// otherStation is an invented station next to the aerodrome.
func otherStation(icao string) weather.Station {
	station := ownStation()
	station.ICAO = icao
	return station
}

// pinnedReport are the reports of a pinned station 8 NM away, without those which are empty.
func pinnedReport(t *testing.T, now time.Time, icao, role, metar, taf string) briefing.StationReportInput {
	t.Helper()
	rep := briefing.StationReportInput{
		Selected: weather.SelectedStation{
			Station: otherStation(icao), DistanceNM: 8, BearingDeg: 90, ElevDiffFt: 30,
			Category: weather.StationCategoryReference, PinRole: role,
		},
	}
	if metar != "" {
		parsed, err := weather.SelectLatestMetar(metar, now)
		rep.Metar, rep.MetarParseErr = parsed, err
		rep.MetarFetched, rep.MetarFetchedAt, rep.MetarRaw = true, now, metar
	}
	if taf != "" {
		briefing.TafReportForTest(&rep, taf, now)
	}
	return rep
}

// tafStationReport is the METAR of a station which is pinned for its TAF.
func tafStationReport(t *testing.T, now time.Time, metar string) briefing.StationReportInput {
	t.Helper()
	return pinnedReport(t, now, "LZT1", "taf", metar, "")
}

// evaluateDeparting evaluates a quick check which departs 45 min after the reports are read.
func evaluateDeparting(t *testing.T, reports ...briefing.StationReportInput) briefing.EvalResult {
	t.Helper()
	now := atClock(9, 15)
	res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(10, 0), reports...))
	require.NoError(t, err)
	return res
}

// evaluateWithTafStation evaluates the own METAR and TAF beside the METAR of a station pinned for its TAF.
func evaluateWithTafStation(t *testing.T, own, other string) briefing.EvalResult {
	t.Helper()
	now := atClock(9, 15)
	return evaluateDeparting(t, reportsAt(t, now, own, calmTaf), tafStationReport(t, now, other))
}

func notesOf(res briefing.EvalResult, noteID string) []briefing.Finding {
	return slices.DeleteFunc(slices.Clone(res.Findings), func(f briefing.Finding) bool {
		return f.NoteID == nil || *f.NoteID != noteID
	})
}

func ratingOf(t *testing.T, res briefing.EvalResult, check string) string {
	t.Helper()
	return *findCheck(t, res.Findings, "LZA1", check).Rating
}

func TestEvaluate_TheMetarOfATafStationIsANoteBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		groups string
		want   string
	}{
		"fog":                  {"31006KT 0300 FG OVC002 02/02 Q1013", "Fog, ceiling 200 ft, temp/dewpoint spread 0.0 C"},
		"rain":                 {"31006KT 9999 -RA FEW040 10/02 Q1013", "-RA"},
		"wind over a red":      {"31030KT 9999 FEW040 10/02 Q1013", "Surface wind over the red limit"},
		"inoperative sensor":   {"31006KT 9999 // FEW040 10/02 Q1013", "present weather not reported"},
		"unreadable group":     {"31006KT 9999 FEW040 10/02 Q1013 ABCDEF", "unreadable groups"},
		"low dewpoint spread":  {"31006KT 9999 FEW040 10/09 Q1013", "Temp/dewpoint spread 1.0 C"},
		"nothing to note":      {calmGroups, ""},
		"unreadable and worse": {"31006KT 4000 BR FEW040 10/02 Q1013 ABCDEF", "Visibility 4.0 km, unreadable groups"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateWithTafStation(t, calmMetar, tafHead+tc.groups)

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			for _, f := range res.Findings {
				assert.NotContains(t, f.Values, "via_station", name)
			}
			notes := notesOf(res, briefing.NoteIDTafStationMetar)
			if tc.want == "" {
				assert.Empty(t, notes, name)
				return
			}
			require.Len(t, notes, 1, name)
			assert.Nil(t, notes[0].Rating, name)
			assert.Equal(t, "LZT1", notes[0].Values["station_icao"], name)
			assert.Contains(t, notes[0].Reason, "Report of LZT1, 0900Z, used for its forecast: ", name)
			assert.Contains(t, notes[0].Reason, tc.want+". Not part of the rating.", name)
			assert.Len(t, notes[0].InputIDs, 1, name)
		})
	}
}

func TestEvaluate_ReportsOfATafStationWhichCannotBeReadSetNoCapBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	for name, metar := range map[string]string{
		"unreadable line":   "METAR LZT1 ??",
		"further same time": tafHead + calmGroups + "\n" + tafHead + "31006KT 8000 FEW040 10/02 Q1013",
		"line from future":  "METAR LZT1 261100Z " + calmGroups + "\n" + tafHead + calmGroups,
		"unreadable beside": "METAR LZT1 ??\n" + tafHead + calmGroups,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateWithTafStation(t, calmMetar, metar)

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			assert.Contains(t, notCheckedText(res), "LZT1", name)
			require.Len(t, notesOf(res, briefing.NoteIDTafStationMetar), 1, name)

			// without the own report the same answer bars green
			now := atClock(9, 15)
			alone := evaluateDeparting(t, reportsAt(t, now, ownHead+"31006KT FEW040 10/02 Q1013", calmTaf),
				tafStationReport(t, now, metar))
			assert.NotEqual(t, briefing.RatingGreen, ratingOf(t, alone, rules.CheckVisibility), name)
		})
	}
}

func TestEvaluate_HazardsOfATafStationRateOrBarGreenBesideACompleteOwnReport(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		groups string
		check  string
		want   string
	}{
		"thunderstorm":     {"31006KT 9999 TSRA FEW040CB", rules.CheckThunderstorm, briefing.RatingRed},
		"cumulonimbus":     {"31006KT 9999 FEW040CB", rules.CheckThunderstorm, briefing.RatingRed},
		"freezing rain":    {"31006KT 9999 FZRA FEW040", rules.CheckFreezingPrecip, briefing.RatingRed},
		"recent storm":     {"31006KT 9999 FEW040 RETS", rules.CheckThunderstorm, briefing.RatingAmber},
		"trend with storm": {"31006KT 9999 FEW040 TEMPO TSRA", rules.CheckThunderstorm, briefing.RatingRed},
		"hail":             {"31006KT 9999 GR FEW040", rules.CheckVisibility, briefing.RatingPurple},
		"funnel cloud":     {"31006KT 9999 +FC FEW040", rules.CheckCeiling, briefing.RatingPurple},
		"wind shear":       {"31006KT 9999 FEW040 WS R31", rules.CheckCrosswind, briefing.RatingPurple},
		"recent squall":    {"31006KT 9999 FEW040 RESQ", rules.CheckSurfaceWind, briefing.RatingPurple},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateWithTafStation(t, calmMetar, tafHead+tc.groups)

			finding := findCheck(t, res.Findings, "LZA1", tc.check)
			assert.Equal(t, tc.want, *finding.Rating, name)
			assert.NotEqual(t, briefing.RatingGreen, res.Overall.Rating, name)
			if tc.want == briefing.RatingPurple {
				return
			}
			assert.Equal(t, "LZT1", finding.Values["station_icao"], name)
			assert.Equal(t, "LZT1", finding.Values["via_station"], name)
			assert.InDelta(t, 8.0, finding.Values["distance_nm"], 1e-9, name)
			assert.Equal(t, 30, finding.Values["elev_diff_ft"], name)
			assert.NotContains(t, finding.Reason, "via ", name)
		})
	}
}

func TestEvaluate_ATafStationMakesAnIncompleteOwnCheckWorseAndNeverGreen(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		own, other string
		check      string
		want       string
		via        bool
	}{
		"fog beside no visibility": {
			"31006KT FEW040 10/02", "31006KT 0300 FG FEW040", rules.CheckVisibility, briefing.RatingRed, true,
		},
		"clear beside no visibility": {
			"31006KT FEW040 10/02", calmGroups, rules.CheckVisibility, briefing.RatingPurple, false,
		},
		"low cloud beside an unreadable base": {
			"31006KT 9999 BKN/// 10/02", "31006KT 9999 OVC004", rules.CheckCeiling, briefing.RatingRed, true,
		},
		"strong wind beside no wind": {
			"/////KT 9999 FEW040 10/02", "31030KT 9999 FEW040", rules.CheckSurfaceWind, briefing.RatingRed, true,
		},
		"calm beside no wind": {
			"/////KT 9999 FEW040 10/02", calmGroups, rules.CheckSurfaceWind, briefing.RatingPurple, false,
		},
		"low spread beside no dewpoint": {
			"31006KT 9999 FEW040", "31006KT 9999 FEW040 10/09", rules.CheckDewpointSpread, briefing.RatingAmber, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateWithTafStation(t, ownHead+tc.own+" Q1013", tafHead+tc.other)

			finding := findCheck(t, res.Findings, "LZA1", tc.check)
			assert.Equal(t, tc.want, *finding.Rating, name)
			if tc.via {
				assert.Equal(t, "LZT1", finding.Values["via_station"], name)
			} else {
				assert.NotContains(t, finding.Values, "via_station", name)
			}
		})
	}
}

func TestEvaluate_ATafStationIsNoCurrentLocalMetar(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, reports := range map[string][]briefing.StationReportInput{
		"only its METAR": {tafReport(now, calmTaf), tafStationReport(t, now, tafHead+calmGroups)},
		"only its METAR and TAF": {
			pinnedReport(t, now, "LZT1", "taf", tafHead+calmGroups, "TAF LZT1 260800Z 2609/2712 31006KT 9999 FEW040"),
		},
		"only its METAR and no TAF": {tafStationReport(t, now, tafHead+calmGroups)},
		"only its strong wind": {
			tafReport(now, calmTaf), tafStationReport(t, now, tafHead+"31030KT 9999 FEW040 10/02"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reports...)

			assert.Empty(t, greenWeatherChecks(res), name)
			assert.Empty(t, notesOf(res, briefing.NoteIDTafStationMetar), name)
		})
	}
}

func TestEvaluate_TheTrendOfATafStationAfterTheWindowFollowsItsUse(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	etd := atClock(9, 40)
	for name, tc := range map[string]struct {
		trend string
		check string
		want  string
	}{
		"storm": {"TEMPO FM1045 TSRA", rules.CheckThunderstorm, briefing.RatingAmber},
		"fog":   {"TEMPO FM1045 0300 FG", rules.CheckVisibility, briefing.RatingGreen},
		"wind":  {"TEMPO FM1045 31030KT", rules.CheckSurfaceWind, briefing.RatingGreen},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, err := evaluateChecked(t, quickCheckAt(t, now, etd, reportsAt(t, now, calmMetar, calmTaf),
				tafStationReport(t, now, tafHead+calmGroups+" "+tc.trend)))
			require.NoError(t, err)

			assert.Equal(t, tc.want, ratingOf(t, res, tc.check), name)
		})
	}
}

func TestEvaluate_AnUnreadableGroupOfATafStationBarsAnIncompleteOwnCheck(t *testing.T) {
	t.Parallel()

	// without a METAR of the aerodrome, its checks depend on what the other stations report
	now := atClock(9, 15)
	res := evaluateDeparting(t, tafReport(now, calmTaf),
		pinnedReport(t, now, "LZT2", "reference", "METAR LZT2 260900Z "+calmGroups, ""),
		tafStationReport(t, now, tafHead+calmGroups+" ABCDEF"))

	visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
	assert.Equal(t, briefing.RatingPurple, *visibility.Rating)
	assert.Contains(t, visibility.Reason, "unrecognized group in weather report")
	assert.Empty(t, greenWeatherChecks(res))
}

func TestEvaluate_TheNoteOfATafStationCoversTrendsAndObscurations(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		groups string
		want   []string
	}{
		"a trend with wind, fog and low ceiling": {
			calmGroups + " TEMPO 31030G45KT 0300 FG OVC002",
			[]string{"fog", "ceiling 200 ft", "over the red limit"},
		},
		"fog without a visibility":            {"31006KT //// FG FEW040 10/02 Q1013", []string{"Fog"}},
		"mist without a visibility":           {"31006KT //// BR FEW040 10/02 Q1013", []string{"BR"}},
		"haze without a visibility":           {"31006KT //// HZ FEW040 10/02 Q1013", []string{"HZ"}},
		"fog in a trend without a visibility": {calmGroups + " TEMPO FG", []string{"Fog"}},
		"rain in a trend":                     {calmGroups + " TEMPO 4000 +RA", []string{"isibility 4.0 km", "+ra"}},
		"an unreadable cloud base":            {"31006KT 0800 FG VV/// 02/02 Q1013", []string{"cloud base not readable"}},
		"a trend wind only":                   {calmGroups + " BECMG 31030KT", []string{"over the red limit"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateWithTafStation(t, calmMetar, tafHead+tc.groups)

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			notes := notesOf(res, briefing.NoteIDTafStationMetar)
			require.Len(t, notes, 1, name)
			for _, want := range tc.want {
				assert.Contains(t, strings.ToLower(notes[0].Reason), strings.ToLower(want), name)
			}
		})
	}
}

func TestEvaluate_TheAfterWindowPassTakesTheTafStationValuesOff(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	res := evaluateDeparting(t,
		reportsAt(t, now, calmMetar, calmTaf+" TEMPO 2611/2612 22040KT"),
		pinnedReport(t, now, "LZT1", "taf", "", "TAF LZT1 260800Z 2609/2712 22011KT 9999 FEW040"))

	wind := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	require.Contains(t, wind.Reason, "after the window")
	for _, key := range []string{"via_station", "distance_nm", "elev_diff_ft"} {
		assert.NotContains(t, wind.Values, key, wind.Reason)
	}
}

func TestEvaluate_TheFogOfATafStationNoteIsNoFogOfTheWindow(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	res := evaluateDeparting(t,
		reportsAt(t, now, ownHead+"31006KT 9999 FEW040 10/02 Q1013", calmTaf+" TEMPO 2611/2612 FG"),
		tafStationReport(t, now, tafHead+"31006KT 0300 FG OVC002 02/02 Q1013"))

	notes := notesOf(res, briefing.NoteIDAfterWindowHazard)
	require.Len(t, notes, 1)
	assert.Contains(t, strings.ToLower(notes[0].Reason), "fog")
}

func TestEvaluate_ACeilingKeepsItsElevationDifference(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, report := range map[string]briefing.StationReportInput{
		"own": reportsAt(t, now, calmMetar, calmTaf),
		"reference": pinnedReport(t, now, "LZT2", "reference", "METAR LZT2 260900Z "+calmGroups,
			"TAF LZT2 260800Z 2609/2712 31006KT 9999 FEW040"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, report)

			assert.Contains(t, findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Values, "elev_diff_ft", name)
		})
	}
}
