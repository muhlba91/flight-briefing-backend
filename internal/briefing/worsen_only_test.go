package briefing_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// proxyMetar is the METAR of an automatically chosen distant station without a TAF.
func proxyMetar(t *testing.T, metar string) briefing.StationReportInput {
	t.Helper()
	rep := onlyMetar(t, "", true, metar)
	rep.Selected.Category = weather.StationCategoryDistantProxy
	return rep
}

func ownTaf(t *testing.T) briefing.StationReportInput {
	t.Helper()
	rep := reportsAt(t, atClock(9, 15), calmMetar, calmTaf)
	rep.Metar, rep.Selected.Station.Reports = nil, []string{"taf"}
	return rep
}

func allWeatherAndWindChecks() []string {
	return []string{
		rules.CheckCeiling, rules.CheckVisibility, rules.CheckThunderstorm, rules.CheckFreezingPrecip,
		rules.CheckCrosswind, rules.CheckTailwind, rules.CheckSurfaceWind, rules.CheckGustSpread,
	}
}

func TestEvaluate_AStationWhichCannotGiveGreenDoesNotStandInForTheOwnDewpoint(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const noDewpoint = ownHead + "31006KT 9999 FEW040 10/// Q1013"

	t.Run("a distant proxy 2.5 h ahead", func(t *testing.T) {
		t.Parallel()
		res := evaluateAhead(t, reportsAt(t, now, noDewpoint, calmTaf), proxyMetar(t, tafHead+calmGroups))

		assert.Equal(t, briefing.RatingPurple, ratingOf(t, res, rules.CheckDewpointSpread))
		assert.NotEqual(t, briefing.RatingGreen, res.Overall.Rating)
		assert.NotContains(t, notCheckedText(res), "no METAR which can give green")
	})
	t.Run("a distant proxy without dewpoint beside a TAF", func(t *testing.T) {
		t.Parallel()
		res := evaluateAhead(t, ownTaf(t), proxyMetar(t, tafHead+"31006KT 9999 FEW040 10/// Q1013"))

		assert.Equal(t, briefing.RatingGreen, res.Overall.Rating)
		assert.Contains(t, notCheckedText(res), "LZA1 temp/dewpoint spread (no METAR which can give green)")
	})
	t.Run("an older TAF station listed first", func(t *testing.T) {
		t.Parallel()
		older := tafStationReport(t, now, "METAR LZT1 260800Z "+calmGroups)
		res := evaluateAhead(t, older, reportsAt(t, now, noDewpoint, calmTaf))

		spread := findCheck(t, res.Findings, "LZA1", rules.CheckDewpointSpread)
		assert.Equal(t, briefing.RatingPurple, *spread.Rating)
		assert.NotContains(t, spread.Values, "via_station")
		assert.Len(t, spread.InputIDs, 1)
		require.NotNil(t, spread.StaleAt)
		// the start of the departure refresh window ends it before the METAR does
		assert.Equal(t, atClock(9, 45), spread.StaleAt.UTC())
	})
	t.Run("an amber spread of another station lists the own gap", func(t *testing.T) {
		t.Parallel()
		res := evaluateAhead(t, reportsAt(t, now, noDewpoint, calmTaf),
			proxyMetar(t, tafHead+"31006KT 9999 FEW040 10/09 Q1013"))

		assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, rules.CheckDewpointSpread))
		assert.Contains(t, notCheckedText(res), "LZA1 METAR without dewpoint")
	})
}

func TestEvaluate_ABrokenReportWhichMayOnlyWorsenLeavesAnUnknownCheckUnknown(t *testing.T) {
	t.Parallel()

	const broken = "METAR LZT1 260900Z /////KT //// // BKN/// 10/02 Q1013"

	t.Run("a distant pin", func(t *testing.T) {
		t.Parallel()
		res := evaluateDeparting(t, onlyMetar(t, "reference", true, broken))

		for _, check := range allWeatherAndWindChecks() {
			assert.Equal(t, briefing.RatingUnknown, ratingOf(t, res, check), check)
		}
	})
	t.Run("a distant proxy 2.5 h ahead", func(t *testing.T) {
		t.Parallel()
		res := evaluateAhead(t, proxyMetar(t, broken))

		for _, check := range allWeatherAndWindChecks() {
			assert.Equal(t, briefing.RatingUnknown, ratingOf(t, res, check), check)
		}
	})
	t.Run("a distant proxy under 2 h stays incomplete", func(t *testing.T) {
		t.Parallel()
		res := evaluateDeparting(t, proxyMetar(t, tafHead+calmGroups))

		for _, check := range allWeatherAndWindChecks() {
			assert.Equal(t, briefing.RatingPurple, ratingOf(t, res, check), check)
		}
	})
	t.Run("what it can tell still counts", func(t *testing.T) {
		t.Parallel()
		res := evaluateAhead(t, proxyMetar(t, "METAR LZT1 260900Z ///30KT 0800 TS BKN005CB 10/02 Q1013"))

		assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckVisibility))
		assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckThunderstorm))
		assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckSurfaceWind))
		assert.Equal(t, briefing.RatingRed, ratingOf(t, res, rules.CheckCrosswind))
		assert.Equal(t, briefing.RatingUnknown, ratingOf(t, res, rules.CheckFreezingPrecip))
	})
}

func TestEvaluate_AnUnknownWindCheckNamesNoReportWhichOnlyWorsens(t *testing.T) {
	t.Parallel()

	for name, report := range map[string]func(*testing.T, string) briefing.StationReportInput{
		"a distant pin": func(t *testing.T, metar string) briefing.StationReportInput {
			t.Helper()
			return onlyMetar(t, "reference", true, metar)
		},
		"a distant proxy": proxyMetar,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// only the surface wind is over a limit
			res := evaluateAhead(t, report(t, tafHead+"31016KT 9999 FEW040 10/02 Q1013"))

			assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, rules.CheckSurfaceWind))
			for _, check := range []string{rules.CheckTailwind, rules.CheckGustSpread, rules.CheckCrosswind} {
				f := findCheck(t, res.Findings, "LZA1", check)
				assert.Equal(t, briefing.RatingUnknown, *f.Rating, check)
				assert.Empty(t, f.InputIDs, check)
				if check == rules.CheckGustSpread {
					assert.Nil(t, f.StaleAt, check)
				}
			}
			assert.Empty(t, findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind).Values["runway_ends"])
		})
	}
}

func TestEvaluate_RunwayEndsOfAWorsenOnlyStationComeWithTheirWind(t *testing.T) {
	t.Parallel()

	res := evaluateRunways(t, atClock(10, 0), true,
		onlyMetar(t, "reference", true, tafHead+"22016KT 9999 FEW040 10/02 Q1013"))

	crosswindCheck := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	assert.Equal(t, briefing.RatingUnknown, *crosswindCheck.Rating)
	assert.Equal(t, "22", crosswindCheck.Values["chosen_designator"])
	assert.NotNil(t, crosswindCheck.Values["wind_dir_true_deg"])
	assert.Equal(t, 16, crosswindCheck.Values["steady_headwind_display_kt"])
}

func TestEvaluate_TheFogOfATafStationNoteIsNoHazardAfterTheWindow(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for _, trend := range []string{"TEMPO FG", "TEMPO FM1045 FG"} {
		res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(9, 40),
			reportsAt(t, now, calmMetar, calmTaf), tafStationReport(t, now, tafHead+calmGroups+" "+trend)))
		require.NoError(t, err)

		assert.Empty(t, notesOf(res, briefing.NoteIDAfterWindowHazard), trend)
	}
}

func TestEvaluate_PresentWeatherWhichIsNotReportedIsListedOncePerStation(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const (
		sensor = "present weather sensor inoperative (//)"
		silent = "31006KT 9999 // FEW040 10/02 Q1013"
	)
	listed := func(res briefing.EvalResult) []string {
		var items []string
		for _, item := range res.NotChecked {
			if item.Item == sensor || strings.HasSuffix(item.Item, "without present weather") {
				items = append(items, item.Item)
			}
		}
		return items
	}

	own := evaluateAhead(t, reportsAt(t, now, ownHead+silent, calmTaf))
	assert.Equal(t, []string{sensor}, listed(own))

	for name, report := range map[string]briefing.StationReportInput{
		"a reference station": pinnedReport(t, now, "LZT1", "reference", tafHead+silent, ""),
		"a TAF station":       tafStationReport(t, now, tafHead+silent),
	} {
		res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf), report)
		assert.Equal(t, []string{"LZT1 METAR without present weather"}, listed(res), name)
	}
}

func TestEvaluate_AProxyWhichWorsensOneWindCheckChangesNoOther(t *testing.T) {
	t.Parallel()

	const stillTaf = "TAF LZA1 260800Z 2609/2712 00000KT 9999 FEW040"
	now := atClock(9, 15)
	// the own wind is incomplete, so that the proxy counts
	const windless = ownHead + "/////KT 9999 FEW040 10/02 Q1013"
	without := evaluateAhead(t, reportsAt(t, now, windless, stillTaf))
	res := evaluateAhead(t, reportsAt(t, now, windless, stillTaf),
		proxyMetar(t, tafHead+"11016KT 9999 FEW040 10/02 Q1013"))

	assert.Equal(t, briefing.RatingAmber, ratingOf(t, res, rules.CheckSurfaceWind))
	crosswindCheck := findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
	assert.Equal(t, "LZA1", crosswindCheck.Values["station_icao"])
	for _, check := range []string{rules.CheckTailwind, rules.CheckGustSpread} {
		assert.Len(t, findCheck(t, res.Findings, "LZA1", check).InputIDs,
			len(findCheck(t, without.Findings, "LZA1", check).InputIDs), check)
	}
}
