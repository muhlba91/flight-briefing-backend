package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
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
