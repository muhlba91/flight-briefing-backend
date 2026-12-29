package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const distantTaf = "TAF LZT3 260800Z 2609/2712 31006KT 9999 FEW040"

// distantPin are the reports of a station which is pinned outside the limits for reference stations.
func distantPin(t *testing.T, now time.Time, role string, elevDiff int, metar string) briefing.StationReportInput {
	t.Helper()
	rep := pinnedReport(t, now, "LZT3", role, metar, distantTaf)
	rep.Selected.DistanceNM, rep.Selected.ElevDiffFt = 37, elevDiff
	rep.Selected.Category = weather.StationCategoryDistantPin
	if role == "" {
		rep.Selected.Category = weather.StationCategoryDistantProxy
	}
	return rep
}

// evaluateDistant evaluates a quick check at an aerodrome without reports of its own, departing 2.5 h after they are read.
func evaluateDistant(t *testing.T, reports ...briefing.StationReportInput) briefing.EvalResult {
	t.Helper()
	res, err := evaluateChecked(t, quickCheckAt(t, atClock(9, 15), atClock(11, 45), reports...))
	require.NoError(t, err)
	return res
}

func TestEvaluate_TheTafOfADistantPinCovers(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		role     string
		elevDiff int
		metar    string
	}{
		"a reference pin":           {"reference", 200, ""},
		"a taf pin":                 {"taf", 200, ""},
		"at the elevation limit":    {"taf", -1500, ""},
		"beside its good METAR":     {"reference", 200, "METAR LZT3 260900Z " + calmGroups},
		"as a taf pin with a METAR": {"taf", 200, "METAR LZT3 260900Z " + calmGroups},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDistant(t, distantPin(t, now, tc.role, tc.elevDiff, tc.metar))

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			notes := notesOf(res, briefing.NoteIDDistantForecast)
			require.Len(t, notes, 1, name)
			assert.Equal(t, "Forecast from LZT3, 37 NM away. No report from LZA1 or nearby.", notes[0].Reason, name)
			assert.Equal(t, "LZT3", notes[0].Values["station_icao"], name)
		})
	}
}

func TestEvaluate_ADistantForecastBesideALocalReportSaysOnlyWhereItIsFrom(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	res := evaluateDeparting(t,
		reportsAt(t, now, calmMetar, "TAF LZA1 260800Z NIL"),
		distantPin(t, now, "reference", 200, ""))

	notes := notesOf(res, briefing.NoteIDDistantForecast)
	require.Len(t, notes, 1)
	assert.Equal(t, "Forecast from LZT3, 37 NM away.", notes[0].Reason)
}

func TestEvaluate_ADistantPinOutsideTheElevationLimitDoesNotCover(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		role     string
		elevDiff int
	}{
		"higher": {"reference", 1600},
		"lower":  {"taf", -1600},
		"own":    {"own", 1600},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDistant(t, distantPin(t, now, tc.role, tc.elevDiff, ""))

			assert.Empty(t, greenWeatherChecks(res), name)
			assert.Empty(t, notesOf(res, briefing.NoteIDDistantForecast), name)
			assert.Contains(t, notCheckedText(res), "LZT3 TAF not used as forecast: elevation differs by", name)
		})
	}
}

func TestEvaluate_AnAutomaticDistantProxyStaysCapped(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	res := evaluateDistant(t, distantPin(t, now, "", 200, ""))

	assert.Empty(t, greenWeatherChecks(res))
	assert.Empty(t, notesOf(res, briefing.NoteIDDistantForecast))
}

func TestEvaluate_TheMetarOfADistantPinOnlyMakesWorse(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	storm := "METAR LZT3 260900Z 31006KT 9999 +TSRA FEW040CB 10/02 Q1013"

	t.Run("a good one under 2 h gives no green", func(t *testing.T) {
		t.Parallel()
		res := evaluateDeparting(t, distantPin(t, now, "reference", 200, "METAR LZT3 260900Z "+calmGroups))
		assert.Empty(t, greenWeatherChecks(res))
	})
	for name, role := range map[string]string{"departure": "reference", "departure as a taf pin": "taf"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := evaluateDeparting(t, distantPin(t, now, role, 200, storm))
			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckThunderstorm), name)
		})
	}
	for _, role := range []string{briefing.RoleDestination, briefing.RoleAlternate} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			in := quickCheckAt(t, now, atClock(10, 0), distantPin(t, now, "reference", 200, storm))
			in.Aerodromes[0].Role = role
			res, err := evaluateChecked(t, in)
			require.NoError(t, err)
			assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckThunderstorm), role)
		})
	}
}

func TestEvaluate_ADistantPinIsCalledThatWhereItCapsGreen(t *testing.T) {
	t.Parallel()

	res := evaluateDistant(t, distantPin(t, atClock(9, 15), "reference", 1600, ""))

	for _, check := range []string{rules.CheckCeiling, rules.CheckCrosswind, rules.CheckSurfaceWind} {
		finding := findCheck(t, res.Findings, "LZA1", check)
		assert.Contains(t, finding.Reason, "only distant pin", check)
		assert.NotContains(t, finding.Reason, "proxy", check)
	}
}

func TestEvaluate_AGoodWindOfADistantPinDecidesNothing(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const (
		ownTaf = "TAF LZA1 260800Z 2609/2712 31004KT 9999 FEW040"
		other  = "METAR LZT3 260900Z 16008KT 9999 FEW040 10/02 Q1013"
	)
	// only the METAR of the distant station, so that no TAF of it can decide a check
	metarOnly := func(t *testing.T, role string) briefing.StationReportInput {
		t.Helper()
		rep := distantPin(t, now, role, 200, other)
		rep.Taf, rep.TafFetched, rep.TafRaw = nil, false, ""
		rep.Selected.Station.Reports = []string{"metar"}
		return rep
	}
	own := reportsAt(t, now, ownHead+"31004KT 9999 FEW040 10/02 Q1013", ownTaf)
	for name, evaluate := range map[string]func(*testing.T) briefing.EvalResult{
		"a distant pin": func(t *testing.T) briefing.EvalResult {
			t.Helper()
			return evaluateDeparting(t, own, metarOnly(t, "reference"))
		},
		// without an own METAR the one of the TAF station can make worse
		"a distant TAF station": func(t *testing.T) briefing.EvalResult {
			t.Helper()
			return evaluateAhead(t, tafReport(now, ownTaf), metarOnly(t, "taf"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluate(t)

			for _, check := range []string{
				rules.CheckCrosswind, rules.CheckTailwind, rules.CheckSurfaceWind, rules.CheckGustSpread,
			} {
				finding := findCheck(t, res.Findings, "LZA1", check)
				assert.Equal(t, briefing.RatingGreen, *finding.Rating, check)
				assert.Equal(t, "LZA1", finding.Values["station_icao"], check)
				assert.NotContains(t, finding.Reason, "LZT3", check)
				// the crosswind check also names a report which worsens a runway end
				if check != rules.CheckCrosswind {
					assert.LessOrEqual(t, len(finding.InputIDs), 2, check)
				}
			}
			crosswindCheck := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
			assert.Equal(t, "31", crosswindCheck.Values["chosen_designator"])
		})
	}
}

func TestEvaluate_WithOnlyMetarsWhichNeverGiveGreenTheSpreadGapIsNamed(t *testing.T) {
	t.Parallel()

	res := evaluateDistant(t,
		distantPin(t, atClock(9, 15), "reference", 200, "METAR LZT3 260900Z "+calmGroups))

	assert.NotContains(t, notCheckedText(res), "TAF has no T/Td")
	assert.Contains(t, notCheckedText(res), "LZA1 temp/dewpoint spread (no METAR which can give green)")
}

func TestEvaluate_AStationWhichNeverGivesGreenDecidesOnlyTheChecksItMakesWorse(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const other = "METAR LZT3 260900Z 11016KT 9999 FEW040 10/02 Q1013"
	for name, tc := range map[string]struct {
		own  string
		role string
		same []string
		// stations are those of the checks which stay as without the other METAR
		rating string
	}{
		"a distant pin": {
			"31006KT", "reference",
			[]string{rules.CheckCrosswind, rules.CheckGustSpread},
			briefing.RatingGreen,
		},
		"a TAF station while the own wind is incomplete": {
			"/////KT", "taf", []string{rules.CheckGustSpread}, briefing.RatingPurple,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			other := distantPin(t, now, tc.role, 200, other)
			other.Taf, other.TafFetched, other.TafRaw = nil, false, ""
			other.Selected.Station.Reports = []string{"metar"}
			res := evaluateDeparting(t,
				reportsAt(t, now, ownHead+tc.own+" 9999 FEW040 10/02 Q1013",
					"TAF LZA1 260800Z 2609/2712 00000KT 9999 FEW040"), other)

			assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, rules.CheckSurfaceWind), name)
			for _, check := range tc.same {
				finding := findCheck(t, res.Findings, "LZA1", check)
				assert.Equal(t, tc.rating, *finding.Rating, check)
				assert.Equal(t, "LZA1", finding.Values["station_icao"], check)
				assert.NotContains(t, finding.Reason, "LZT3", check)
				assert.NotContains(t, finding.Values, "via_station", check)
				if check != rules.CheckCrosswind {
					assert.LessOrEqual(t, len(finding.InputIDs), 2, check)
				}
			}
			if tc.rating == briefing.RatingGreen {
				crosswindCheck := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
				assert.Equal(t, "31", crosswindCheck.Values["chosen_designator"])
				assert.InDelta(t, 310, crosswindCheck.Values["wind_dir_true_deg"], 10)
			}
		})
	}
}
