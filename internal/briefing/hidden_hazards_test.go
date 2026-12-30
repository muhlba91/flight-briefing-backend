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

// referenceTafReport is the TAF of an invented station next to the aerodrome.
func referenceTafReport(now time.Time, raw string) briefing.StationReportInput {
	station := ownStation()
	station.ICAO = "LZA9"
	rep := briefing.StationReportInput{
		Selected: weather.SelectedStation{
			Station: station, DistanceNM: 8, BearingDeg: 90, Category: weather.StationCategoryReference,
		},
	}
	briefing.TafReportForTest(&rep, raw, now)
	return rep
}

func TestEvaluate_UnknownGroupsOfATafWhichMissesTheWindowPreventGreen(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	const later = "TAF LZA9 260800Z 2618/2718 31006KT CAVOK"

	for name, tc := range map[string]struct {
		taf   string
		green bool
	}{
		"unrecognized group":                   {later + " QQQ", false},
		"unrecognized group in a change group": {later + " TEMPO 2620/2622 QQQ", false},
		"corrupt change group":                 {later + " BECMG", false},
		"read in full":                         {later, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// no TAF of the aerodrome itself, which would take precedence
			covering := pinnedReport(t, now, "LZT2", "reference", "", "TAF LZT2 260800Z 2609/2712 31006KT 9999 FEW040")
			res, err := evaluateChecked(t, quickCheckAt(t, now, etd,
				covering, referenceTafReport(now, tc.taf)))
			require.NoError(t, err, name)
			if tc.green {
				assert.NotEmpty(t, greenWeatherChecks(res), name)
			} else {
				assert.Empty(t, greenWeatherChecks(res), name)
				assert.Contains(t, notCheckedText(res), "LZA9 TAF unrecognized group", name)
			}
		})
	}
}

func TestEvaluate_RecentThunderstormAndFreezingPrecipitationRateAmber(t *testing.T) {
	t.Parallel()

	soon := utcTime(2026, time.December, 26, 9, 45)
	for code, check := range map[string]string{
		"RETS":   rules.CheckThunderstorm,
		"RETSRA": rules.CheckThunderstorm,
		"REFZRA": rules.CheckFreezingPrecip,
		"REFZDZ": rules.CheckFreezingPrecip,
		"REFZUP": rules.CheckFreezingPrecip,
	} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()

			res := evaluateHazards(t, soon, hazardMetar+" "+code, hazardTaf)
			finding := findCheck(t, res.Findings, "LZA1", check)
			assert.Equal(t, briefing.RatingAmber, *finding.Rating, code)
			assert.Equal(t, "recent weather", finding.Values["callout"], code)
			assert.Contains(t, finding.Reason, "reported at LZA1 (LZA1 METAR) (recent weather)", code)
			// no other check is capped by it
			assert.Empty(t, unratedHazards(res), code)
			ceiling := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
			assert.Equal(t, briefing.RatingGreen, *ceiling.Rating, code)
		})
	}

	res := evaluateHazards(t, soon, hazardMetar+" RETSGR", hazardTaf)
	assert.Equal(t, briefing.RatingAmber, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
	assert.Equal(t, []string{"LZA1 METAR: RETSGR"}, unratedHazards(res))
	assert.Empty(t, greenWeatherChecks(res))

	// a thunderstorm which lasts stays red
	lasting := strings.Replace(hazardMetar, "9999", "9999 TSRA", 1) + " RETS"
	res = evaluateHazards(t, soon, lasting, hazardTaf)
	assert.Equal(t, briefing.RatingRed, *findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm).Rating)
}

func TestEvaluate_BecmgWithWeatherEndsCAVOK(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	const cavok = "TAF LZA1 260800Z 2609/2712 31006KT CAVOK BECMG 2610/2611 "

	for _, group := range []string{"FG", "FZFG"} {
		t.Run(group, func(t *testing.T) {
			t.Parallel()

			res := evaluateTaf(t, now, etd, cavok+group)
			visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, briefing.RatingPurple, *visibility.Rating, group)
			assert.NotContains(t, visibility.Reason, "10 km", group)
			assert.NotContains(t, visibility.Values, "visibility_m", group)
		})
	}

	res := evaluateTaf(t, now, etd, cavok+"-RA")
	ceiling := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
	assert.Equal(t, briefing.RatingGreen, *ceiling.Rating, ceiling.Reason)
	assert.Equal(t, "no_ceiling", ceiling.Values["ceiling_state"])
	assert.NotContains(t, ceiling.Reason, "CAVOK")
}

func TestEvaluate_FogWithoutAVisibilityIsNeverGreen(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	soon := utcTime(2026, time.December, 26, 9, 45)
	const fair = "TAF LZA1 260800Z 2609/2712 31006KT 9999 FEW040 "

	for _, group := range []string{
		"TEMPO 2613/2615 FG", "PROB30 2613/2615 FZFG", "PROB40 TEMPO 2613/2615 FG", "BECMG 2612/2613 FG",
	} {
		t.Run(group, func(t *testing.T) {
			t.Parallel()

			res := evaluateTaf(t, now, etd, fair+group)
			visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, briefing.RatingPurple, *visibility.Rating, visibility.Reason)
		})
	}

	for _, trend := range []string{"TEMPO FG", "BECMG FZFG"} {
		t.Run("METAR "+trend, func(t *testing.T) {
			t.Parallel()

			res := evaluateHazards(t, soon, hazardMetar+" "+trend, hazardTaf)
			visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, briefing.RatingPurple, *visibility.Rating, visibility.Reason)
		})
	}

	// mist leaves the visibility as it was
	res := evaluateTaf(t, now, etd, fair+"TEMPO 2613/2615 BR")
	assert.Equal(t, briefing.RatingGreen, *findCheck(t, res.Findings, "LZA1", rules.CheckVisibility).Rating)
}

func TestEvaluate_FogChangeKeepsALowVisibility(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)

	for name, tc := range map[string]struct {
		before, change, want string
	}{
		"400 m, then fog":          {"0400 -DZ", "FG", briefing.RatingRed},
		"800 m, then fog":          {"0800 BR", "FG", briefing.RatingRed},
		"3000 m, then fog":         {"3000 BR", "FG", briefing.RatingRed},
		"6000 m, then fog":         {"6000 BR", "FG", briefing.RatingAmber},
		"200 m, then freezing fog": {"0200 FG", "FZFG", briefing.RatingRed},
		"6000 m, then fog patches": {"6000 BR", "BCFG", briefing.RatingAmber},
		"8000 m, then fog":         {"8000", "FG", briefing.RatingPurple},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			raw := "TAF LZA1 260800Z 2609/2712 31006KT " + tc.before + " FEW040 BECMG 2610/2611 " + tc.change
			res := evaluateTaf(t, now, etd, raw)

			visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, tc.want, *visibility.Rating, visibility.Reason)
			if tc.want == briefing.RatingPurple {
				// the value before the change is not the forecast one
				assert.NotContains(t, visibility.Values, "visibility_m")
				assert.NotContains(t, visibility.Reason, "8.0 km")
			}
		})
	}
}

func TestEvaluate_ShallowFogAndFogInTheVicinityKeepTheVisibility(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), utcTime(2026, time.December, 26, 14, 0)
	soon := utcTime(2026, time.December, 26, 9, 45)
	const fair = "TAF LZA1 260800Z 2609/2712 31006KT 9999 FEW040 "

	for group, want := range map[string]string{
		"TEMPO 2613/2615 MIFG": briefing.RatingGreen,
		"TEMPO 2613/2615 VCFG": briefing.RatingGreen,
		"BECMG 2610/2611 MIFG": briefing.RatingGreen,
		"BECMG 2610/2611 VCFG": briefing.RatingGreen,
		"TEMPO 2613/2615 BCFG": briefing.RatingPurple,
		"TEMPO 2613/2615 PRFG": briefing.RatingPurple,
	} {
		t.Run(group, func(t *testing.T) {
			t.Parallel()

			res := evaluateTaf(t, now, etd, fair+group)
			visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, want, *visibility.Rating, visibility.Reason)
		})
	}

	for _, trend := range []string{"TEMPO MIFG", "BECMG VCFG"} {
		t.Run("METAR "+trend, func(t *testing.T) {
			t.Parallel()

			res := evaluateHazards(t, soon, hazardMetar+" "+trend, hazardTaf)
			visibility := findCheck(t, res.Findings, "LZA1", rules.CheckVisibility)
			assert.Equal(t, briefing.RatingGreen, *visibility.Rating, visibility.Reason)
		})
	}
}
