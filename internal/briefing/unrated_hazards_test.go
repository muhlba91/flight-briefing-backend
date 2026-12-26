package briefing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	hazardMetar = "METAR LZA1 260850Z 31006KT 9999 FEW040 10/02 Q1013"
	hazardTaf   = "TAF LZA1 260800Z 2609/2712 31006KT 9999 FEW040"
)

func evaluateHazards(t *testing.T, etd time.Time, metar, taf string) briefing.EvalResult {
	t.Helper()
	now := utcTime(2026, time.December, 26, 9, 15)
	report := tafReport(now, taf)
	parsed, err := weather.SelectLatestMetar(metar, now)
	require.NoError(t, err)
	report.Metar, report.MetarFetchedAt = parsed, now
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, report))
	require.NoError(t, err)
	return res
}

func unratedHazards(res briefing.EvalResult) []string {
	var items []string
	for _, n := range res.NotChecked {
		if n.Reason == briefing.ReasonNotRated {
			items = append(items, n.Item)
		}
	}
	return items
}

func TestEvaluate_HazardsWithoutACheckAreListedAndPreventGreen(t *testing.T) {
	t.Parallel()

	soon, later := utcTime(2026, time.December, 26, 9, 45), utcTime(2026, time.December, 26, 14, 0)
	present := []string{"+FC", "VCFC", "SQ", "GR", "SHGS", "VA", "SS", "+DS", "PL", "-RAPL", "PO"}
	metarOnly := []string{
		"RETS", "RETSRA", "REFZRA", "REFZDZ", "RESHGR", "RESQ", "REFC", "REVA", "RESS", "REDS", "REPL",
		"WS R29", "WS ALL RWY",
	}

	for _, code := range append(metarOnly, present...) {
		t.Run("METAR "+code, func(t *testing.T) {
			t.Parallel()
			metar := hazardMetar + " " + code
			if !strings.HasPrefix(code, "RE") && !strings.HasPrefix(code, "WS") {
				metar = strings.Replace(hazardMetar, "9999", "9999 "+code, 1)
			}
			res := evaluateHazards(t, soon, metar, hazardTaf)
			assert.Equal(t, []string{"LZA1 METAR: " + code}, unratedHazards(res))
			assert.Empty(t, greenWeatherChecks(res))
			// at a later departure only the TAF counts
			res = evaluateHazards(t, later, metar, hazardTaf)
			assert.Empty(t, unratedHazards(res))
			assert.NotEmpty(t, greenWeatherChecks(res))
		})
	}
	for _, code := range append([]string{"WS020/24045KT"}, present...) {
		t.Run("TAF "+code, func(t *testing.T) {
			t.Parallel()
			for name, tc := range map[string]struct {
				taf    string
				counts bool
			}{
				"prevailing":           {strings.Replace(hazardTaf, "9999", "9999 "+code, 1), true},
				"TEMPO in the window":  {hazardTaf + " TEMPO 2613/2616 9999 " + code, true},
				"PROB30 in the window": {hazardTaf + " PROB30 2613/2616 9999 " + code, true},
				"BECMG in transition":  {hazardTaf + " BECMG 2613/2615 9999 " + code, true},
				"BECMG settled":        {hazardTaf + " BECMG 2610/2611 9999 " + code, true},
				"FM before the window": {hazardTaf + " FM261100 31006KT 9999 " + code + " FEW040", true},
				"TEMPO before":         {hazardTaf + " TEMPO 2609/2611 9999 " + code, false},
				"BECMG after":          {hazardTaf + " BECMG 2620/2622 9999 " + code, false},
				"replaced by a later FM": {
					strings.Replace(hazardTaf, "9999", "9999 "+code, 1) + " FM261100 31006KT CAVOK", false,
				},
			} {
				res := evaluateHazards(t, later, hazardMetar, tc.taf)
				if tc.counts {
					assert.Equal(t, []string{"LZA1 TAF: " + code}, unratedHazards(res), name)
					assert.Empty(t, greenWeatherChecks(res), name)
				} else {
					assert.Empty(t, unratedHazards(res), name)
					assert.NotEmpty(t, greenWeatherChecks(res), name)
				}
			}
		})
	}

	t.Run("METAR trend", func(t *testing.T) {
		t.Parallel()
		res := evaluateHazards(t, soon, hazardMetar+" TEMPO SHGR", hazardTaf)
		assert.Equal(t, []string{"LZA1 METAR: SHGR"}, unratedHazards(res))
		assert.Empty(t, greenWeatherChecks(res))
	})
	t.Run("several hazards of a report, each once", func(t *testing.T) {
		t.Parallel()
		metar := strings.Replace(hazardMetar, "9999", "9999 SQ GR", 1) + " RESQ TEMPO GR"
		res := evaluateHazards(t, soon, metar, hazardTaf)
		assert.Equal(t, []string{"LZA1 METAR: SQ, GR, RESQ"}, unratedHazards(res))
	})
	t.Run("weather which other checks cover", func(t *testing.T) {
		t.Parallel()
		for _, code := range []string{"+RA", "+SN", "-SHRA", "HZ", "BLSN"} {
			res := evaluateHazards(t, soon, strings.Replace(hazardMetar, "9999", "9999 "+code, 1), hazardTaf)
			assert.Empty(t, unratedHazards(res), code)
			assert.NotEmpty(t, greenWeatherChecks(res), code)
		}
		res := evaluateHazards(t, soon, hazardMetar+" RERA", hazardTaf)
		assert.Empty(t, unratedHazards(res))
		assert.NotEmpty(t, greenWeatherChecks(res))
	})
	t.Run("a worse rating stands", func(t *testing.T) {
		t.Parallel()
		res := evaluateHazards(t, soon, strings.Replace(hazardMetar, "9999", "9999 +TSGR", 1), hazardTaf)
		assert.Equal(t, []string{"LZA1 METAR: +TSGR"}, unratedHazards(res))
		assert.Equal(t, briefing.RatingRed, res.Overall.Rating)
	})
}

func TestEvaluate_HazardsOfChangeGroupsAndRecentWeather(t *testing.T) {
	t.Parallel()

	soon, later := utcTime(2026, time.December, 26, 9, 45), utcTime(2026, time.December, 26, 14, 0)
	t.Run("a wind shear outlasts a BECMG which clears the weather", func(t *testing.T) {
		t.Parallel()
		for _, group := range []string{"CAVOK", "NSW"} {
			taf := hazardTaf + " WS020/24045KT BECMG 2610/2611 " + group
			res := evaluateHazards(t, later, hazardMetar, taf)
			assert.Equal(t, []string{"LZA1 TAF: WS020/24045KT"}, unratedHazards(res), group)
			assert.Empty(t, greenWeatherChecks(res), group)
		}
	})
	t.Run("a change group with a wind shear only", func(t *testing.T) {
		t.Parallel()
		for _, group := range []string{"TEMPO 2613/2616", "BECMG 2610/2611", "PROB40 2613/2616"} {
			res := evaluateHazards(t, later, hazardMetar, hazardTaf+" "+group+" WS020/24045KT")
			assert.Equal(t, []string{"LZA1 TAF: WS020/24045KT"}, unratedHazards(res), group)
			assert.Empty(t, greenWeatherChecks(res), group)
		}
	})
	t.Run("recent hazards of a METAR", func(t *testing.T) {
		t.Parallel()
		for _, code := range []string{"REFZUP", "REGS", "REPO"} {
			res := evaluateHazards(t, soon, hazardMetar+" "+code, hazardTaf)
			assert.Equal(t, []string{"LZA1 METAR: " + code}, unratedHazards(res), code)
			assert.Empty(t, greenWeatherChecks(res), code)
		}
	})
}
