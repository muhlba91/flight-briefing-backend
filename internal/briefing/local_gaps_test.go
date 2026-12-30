package briefing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

// evaluateAhead evaluates a quick check which departs 2.5 h after the reports are read.
func evaluateAhead(t *testing.T, reports ...briefing.StationReportInput) briefing.EvalResult {
	t.Helper()
	now := atClock(9, 15)
	res, err := evaluateChecked(t, quickCheckAt(t, now, atClock(11, 45), reports...))
	require.NoError(t, err)
	return res
}

func TestEvaluate_AGoodMetarTwoToThreeHoursAheadRatesWhatNoTafRates(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		issued string
		ends   time.Time
	}{
		"the departure phase ends it":   {"260900Z", atClock(9, 45)},
		"its age ends it":               {"260750Z", atClock(9, 20)},
		"an older one ends even sooner": {"260746Z", atClock(9, 16)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAhead(t, reportsAt(t, now, "METAR LZA1 "+tc.issued+" "+calmGroups, calmTaf))

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			spread := findCheck(t, res.Findings, "LZA1", rules.CheckDewpointSpread)
			assert.Equal(t, briefing.RatingGreen, *spread.Rating, name)
			require.NotNil(t, spread.StaleAt, name)
			assert.Equal(t, tc.ends, spread.StaleAt.UTC(), name)
		})
	}
}

func TestEvaluate_TheTafStandsBesideAGoodMetarTwoToThreeHoursAhead(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		change string
		check  string
		want   string
	}{
		"low visibility":   {" TEMPO 2611/2613 6000 BR", rules.CheckVisibility, briefing.RatingAmber},
		"a thunderstorm":   {" TEMPO 2611/2613 TSRA", rules.CheckThunderstorm, briefing.RatingRed},
		"a strong wind":    {" TEMPO 2611/2613 31030KT", rules.CheckSurfaceWind, briefing.RatingRed},
		"a gusty wind":     {" TEMPO 2611/2613 31010G22KT", rules.CheckGustSpread, briefing.RatingAmber},
		"a clear forecast": {"", rules.CheckVisibility, briefing.RatingGreen},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAhead(t, reportsAt(t, now, calmMetar, calmTaf+tc.change))

			finding := findCheck(t, res.Findings, "LZA1", tc.check)
			assert.Equal(t, tc.want, *finding.Rating, name)
			assert.Contains(t, finding.Reason, "TAF", name)
			// a METAR which does not rate does not end the check either
			assert.Len(t, finding.InputIDs, 1, name)
		})
	}
}

func TestEvaluate_AMissingSensorTwoToThreeHoursAheadIsListedBesideATaf(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		groups string
		listed string
	}{
		"visibility":      {"31006KT //// FEW040 10/02", "LZA1 METAR without visibility"},
		"present weather": {"31006KT 9999 // FEW040 10/02", "present weather sensor inoperative (//)"},
		"wind":            {"/////KT 9999 FEW040 10/02", "LZA1 METAR without wind"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAhead(t, reportsAt(t, now, ownHead+tc.groups+" Q1013", calmTaf))

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			assert.Contains(t, notCheckedText(res), tc.listed, name)
		})
	}
}

func TestEvaluate_AMissingValueTwoToThreeHoursAheadKeepsItsCapWithoutATafForIt(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		groups string
		check  string
	}{
		"unreadable cloud base": {"31006KT 9999 BKN/// 10/02", rules.CheckCeiling},
		"no cloud information":  {"31006KT 9999 ////// 10/02", rules.CheckCeiling},
		"no dewpoint":           {"31006KT 9999 FEW040 10///", rules.CheckDewpointSpread},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAhead(t, reportsAt(t, now, ownHead+tc.groups+" Q1013", calmTaf))

			assert.Equal(t, briefing.RatingPurple, ratingOf(t, res, tc.check), name)
		})
	}
}

func TestEvaluate_MissingTemperatureInAllLocalMetarsIsOnlyListed(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, groups := range map[string]string{
		"neither":      "31006KT 9999 FEW040 Q1013",
		"no dewpoint":  "31006KT 9999 FEW040 10/// Q1013",
		"both slashed": "31006KT 9999 FEW040 ///// Q1013",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, ownHead+groups, calmTaf))

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			for _, f := range res.Findings {
				if f.CheckCode != nil {
					assert.NotEqual(t, rules.CheckDewpointSpread, *f.CheckCode, name)
				}
			}
			assert.Contains(t, notCheckedText(res), "LZA1 dewpoint spread (METAR missing temperature/dewpoint)", name)
		})
	}
}

func TestEvaluate_UnreportedPresentWeatherNeedsAnotherLocalMetar(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	const inoperative = "31006KT 9999 // FEW040 10/02 Q1013"
	own := reportsAt(t, now, ownHead+inoperative, calmTaf)
	reference := func(groups string) briefing.StationReportInput {
		return pinnedReport(t, now, "LZT2", "reference", "METAR LZT2 260900Z "+groups, "")
	}
	for name, tc := range map[string]struct {
		others []briefing.StationReportInput
		want   string
	}{
		"alone":                  {nil, briefing.RatingPurple},
		"a clear reference":      {[]briefing.StationReportInput{reference(calmGroups)}, briefing.RatingGreen},
		"a reference without it": {[]briefing.StationReportInput{reference(inoperative)}, briefing.RatingPurple},
		"a TAF station":          {[]briefing.StationReportInput{tafStationReport(t, now, tafHead+calmGroups)}, briefing.RatingPurple},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, append([]briefing.StationReportInput{own}, tc.others...)...)

			for _, check := range []string{rules.CheckThunderstorm, rules.CheckFreezingPrecip} {
				assert.Equal(t, tc.want, ratingOf(t, res, check), "%s %s", name, check)
			}
			assert.Contains(t, notCheckedText(res), "present weather", name)
		})
	}
}

func TestEvaluate_AReferenceGapBesideACompleteOwnMetarNeitherCapsNorEnds(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		issued string
		groups string
		listed string
	}{
		"no wind":                {"260900Z", "/////KT 9999 FEW040 10/02", "LZT2 METAR without wind"},
		"no wind group":          {"260900Z", "9999 FEW040 10/02", "LZT2 METAR without wind"},
		"80 min old":             {"260755Z", "31006KT 9999 FEW040 10/02", ""},
		"old without visibility": {"260755Z", "31006KT //// FEW040 10/02", "LZT2 METAR without visibility"},
		"old without weather":    {"260755Z", "31006KT 9999 // FEW040 10/02", "LZT2 METAR without present weather"},
		"old without dewpoint":   {"260755Z", "31006KT 9999 FEW040 10///", "LZT2 METAR without dewpoint"},
		"no dewpoint":            {"260900Z", "31006KT 9999 FEW040 10///", "LZT2 METAR without dewpoint"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			own := reportsAt(t, now, calmMetar, calmTaf)
			alone := evaluateDeparting(t, own)
			res := evaluateDeparting(t, own,
				pinnedReport(t, now, "LZT2", "reference", "METAR LZT2 "+tc.issued+" "+tc.groups+" Q1013", ""))

			assert.Equal(t, briefing.RatingGreen, res.Overall.Rating, name)
			for _, f := range alone.Findings {
				if f.CheckCode == nil || f.StaleAt == nil {
					continue
				}
				got := findCheck(t, res.Findings, "LZA1", *f.CheckCode)
				assert.Equal(t, *f.StaleAt, *got.StaleAt, "%s %s", name, *f.CheckCode)
			}
			if tc.listed == "" {
				assert.NotContains(t, notCheckedText(res), "LZT2 METAR without", name)
			} else {
				assert.Contains(t, notCheckedText(res), tc.listed, name)
			}
		})
	}
}

func TestEvaluate_AReferenceMetarRatesNoCheckBesideACompleteOwnOne(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, tc := range map[string]struct {
		issued string
		groups string
		check  string
	}{
		"old with fog":            {"260755Z", "31006KT 0300 FG FEW040 10/02", rules.CheckVisibility},
		"old with a strong wind":  {"260755Z", "31030KT 9999 FEW040 10/02", rules.CheckSurfaceWind},
		"a gust without speed":    {"260900Z", "310//G35KT 9999 FEW040 10/02", rules.CheckSurfaceWind},
		"unreadable cloud base":   {"260755Z", "31006KT 9999 BKN/// 10/02", rules.CheckCeiling},
		"current without vis":     {"260900Z", "31006KT //// FEW040 10/02", rules.CheckVisibility},
		"an unrecognized group":   {"260755Z", "31006KT 9999 FEW040 10/02 ABCDEF", rules.CheckCeiling},
		"newer without a weather": {"260910Z", "31006KT 9999 FEW040 10/02 //////", rules.CheckCeiling},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateDeparting(t, reportsAt(t, now, calmMetar, calmTaf),
				pinnedReport(t, now, "LZT2", "reference", "METAR LZT2 "+tc.issued+" "+tc.groups+" Q1013", ""))

			assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, tc.check), name)
			// a missing value is no hazard, so it is only listed as unchecked
			said := []string{notCheckedText(res)}
			for _, note := range notesOf(res, briefing.NoteIDOtherStationReport) {
				said = append(said, note.Reason)
			}
			assert.Contains(t, strings.Join(said, "\n"), "LZT2", name)
		})
	}
}

func TestEvaluate_WeatherBesideAMissingVisibilityTwoToThreeHoursAheadIsNamed(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)
	for name, weatherGroups := range map[string]string{
		"heavy snow": "+SN", "mist": "BR", "rain showers": "+SHRA", "haze": "HZ", "smoke": "FU", "two": "-RA BR",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAhead(t,
				reportsAt(t, now, ownHead+"31006KT //// "+weatherGroups+" FEW040 10/09 Q1013", calmTaf))

			assert.Equal(t, briefing.RatingGreen, ratingOf(t, res, rules.CheckVisibility), name)
			assert.Contains(t, notCheckedText(res),
				"LZA1 METAR without visibility (reports "+weatherGroups+")", name)
		})
	}
}
