package briefing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// runwayEnd31 are the values of runway end 31 in the crosswind check.
func runwayEnd31(t *testing.T, res briefing.EvalResult) map[string]any {
	t.Helper()
	ends, ok := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Values["runway_ends"].([]map[string]any)
	require.True(t, ok)
	for _, end := range ends {
		if end["designator"] == "31" {
			return end
		}
	}
	require.Fail(t, "no runway end 31")
	return nil
}

// evaluateRunways evaluates a quick check, also with a runway 22 when crossing is set.
func evaluateRunways(
	t *testing.T,
	etd time.Time,
	crossing bool,
	reports ...briefing.StationReportInput,
) briefing.EvalResult {
	t.Helper()
	in := quickCheckAt(t, atClock(9, 15), etd, reports...)
	if crossing {
		runway := primaryFieldRunways()[0]
		runway.Designator, runway.TrueHeading = "22", f64Ptr(220)
		in.Aerodromes[0].Runways = append(in.Aerodromes[0].Runways, runway)
	}
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)
	return res
}

func TestEvaluate_ARunwayEndShowsAWindWhichMakesNoCheckWorse(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const (
		across = "22016KT 9999 FEW040 10/02 Q1013"
		along  = "31016KT 9999 FEW040 10/02 Q1013"
		taf    = "TAF LZA1 260800Z 2609/2712 31016KT 9999 FEW040"
	)

	t.Run("an own METAR 2.5 h ahead", func(t *testing.T) {
		t.Parallel()
		res := evaluateRunways(t, atClock(11, 45), true, reportsAt(t, now, ownHead+across, taf))

		assert.Equal(t, briefing.RatingRed, runwayEnd31(t, res)["rating"])
		crosswindCheck := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
		// the check and its runway stay those of the reports which rate them
		assert.Equal(t, "31", crosswindCheck.Values["chosen_designator"])
		assert.Equal(t, briefing.RatingGreen, *crosswindCheck.Rating)
		// the METAR which worsens end 31 is named beside the TAF
		assert.Len(t, crosswindCheck.InputIDs, 2)
		assert.Equal(t, "LZA1", crosswindCheck.Values["station_icao"])
	})
	t.Run("an older reference METAR", func(t *testing.T) {
		t.Parallel()
		res := evaluateRunways(t, atClock(10, 0), true, reportsAt(t, now, ownHead+along, taf),
			pinnedReport(t, now, "LZT2", "reference", "METAR LZT2 260850Z "+across, ""))

		assert.Equal(t, briefing.RatingRed, runwayEnd31(t, res)["rating"])
	})
	t.Run("a tailwind", func(t *testing.T) {
		t.Parallel()
		res := evaluateRunways(t, atClock(11, 45), false,
			reportsAt(t, now, ownHead+"13012KT 9999 FEW040 10/02 Q1013", taf))

		assert.Equal(t, 12, runwayEnd31(t, res)["steady_tailwind_display_kt"])
	})
	t.Run("not the METAR of a TAF station which is only a note", func(t *testing.T) {
		t.Parallel()
		res := evaluateRunways(t, atClock(10, 0), true, reportsAt(t, now, ownHead+along, taf),
			tafStationReport(t, now, tafHead+across))

		assert.NotEqual(t, briefing.RatingRed, runwayEnd31(t, res)["rating"])
	})
}

// onlyMetar is the METAR of a pinned station without a TAF, a distant pin when distant is set.
func onlyMetar(t *testing.T, role string, distant bool, metar string) briefing.StationReportInput {
	t.Helper()
	rep := pinnedReport(t, atClock(9, 15), "LZT1", role, metar, "")
	rep.Selected.Station.Reports = []string{"metar"}
	if distant {
		rep.Selected.DistanceNM, rep.Selected.Category = 37, weather.StationCategoryDistantPin
	}
	return rep
}

func TestEvaluate_RunwayEndsShowTheWindOfAStationWhichNeverGivesGreen(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const across = "METAR LZT1 260900Z 22016KT 9999 FEW040 10/02 Q1013"
	own := func(metar string) briefing.StationReportInput {
		rep := reportsAt(t, now, metar, calmTaf)
		rep.Taf, rep.TafFetched, rep.TafRaw = nil, false, ""
		rep.Selected.Station.Reports = []string{"metar"}
		return rep
	}
	for name, reports := range map[string][]briefing.StationReportInput{
		"a taf pin":     {onlyMetar(t, "taf", false, across)},
		"a distant pin": {onlyMetar(t, "reference", true, across)},
		"a taf pin beside an own METAR without wind": {
			own(ownHead + "/////KT 9999 FEW040 10/02 Q1013"), onlyMetar(t, "taf", false, across),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateRunways(t, atClock(10, 0), true, reports...)

			crosswindCheck := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
			assert.Equal(t, briefing.RatingUnknown, *crosswindCheck.Rating, name)
			assert.NotEmpty(t, crosswindCheck.InputIDs, name)
			assert.Equal(t, briefing.RatingRed, runwayEnd31(t, res)["rating"], name)
			ends, ok := crosswindCheck.Values["runway_ends"].([]map[string]any)
			require.True(t, ok)
			for _, end := range ends {
				assert.NotEqual(t, briefing.RatingGreen, end["rating"], "%s %s", name, end["designator"])
				if end["designator"] == "13" {
					assert.Equal(t, briefing.RatingRed, end["rating"], name)
				}
			}
		})
	}
}

func TestEvaluate_AStrongerWindOfTheSameRatingIsShown(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	// along runway 31, over the personal limit for the surface wind
	const taf = "TAF LZA1 260800Z 2609/2712 31016KT 9999 FEW040"
	stronger := func(icao string) string { return "METAR " + icao + " 260900Z 31022KT 9999 FEW040 10/02 Q1013" }
	calmOwn := reportsAt(t, now, calmMetar, taf)
	for name, tc := range map[string]struct {
		station string
		reports []briefing.StationReportInput
	}{
		"a distant pin": {"LZT1", []briefing.StationReportInput{calmOwn, onlyMetar(t, "reference", true, stronger("LZT1"))}},
		"a taf station while the own wind is incomplete": {"LZT1", []briefing.StationReportInput{
			reportsAt(t, now, ownHead+"/////KT 9999 FEW040 10/02 Q1013", taf), onlyMetar(t, "taf", false, stronger("LZT1")),
		}},
		"an older reference METAR": {"LZT2", []briefing.StationReportInput{
			calmOwn,
			pinnedReport(t, now, "LZT2", "reference", strings.Replace(stronger("LZT2"), "0900Z", "0850Z", 1), ""),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, tc.reports...)

			wind := findCheck(t, res.Findings, "LZA1", rules.CheckSurfaceWind)
			assert.Equal(t, briefing.RatingAmber, *wind.Rating, name)
			assert.Equal(t, 22, int(wind.Values["raw_value"].(float64)), "%s: %s", name, wind.Reason)
			assert.Equal(t, tc.station, wind.Values["station_icao"], name)
		})
	}
}

func TestEvaluate_ADistantPinMetarAloneTurnsNoUnknownCheckPurple(t *testing.T) {
	t.Parallel()

	// only the surface wind is over a limit
	res := evaluateDeparting(t,
		onlyMetar(t, "reference", true, "METAR LZT1 260900Z 31016KT 9999 FEW040 10/02 Q1013"))

	assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, rules.CheckSurfaceWind))
	for _, check := range []string{rules.CheckCrosswind, rules.CheckTailwind, rules.CheckGustSpread} {
		assert.Equal(t, briefing.RatingUnknown, ratingOf(t, res, check), check)
	}
}

func TestEvaluate_AMissingOwnDewpointIsListedOnce(t *testing.T) {
	t.Parallel()

	res := evaluateDeparting(t,
		reportsAt(t, atClock(9, 15), ownHead+"31006KT 9999 FEW040 Q1013", calmTaf),
		tafStationReport(t, atClock(9, 15), tafHead+calmGroups))

	assert.Contains(t, notCheckedText(res), "LZA1 dewpoint spread (METAR missing temperature/dewpoint)")
	assert.NotContains(t, notCheckedText(res), "METAR without dewpoint")
}
