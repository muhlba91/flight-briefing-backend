package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/crosswind"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	calmTaf    = "TAF LZA1 260800Z 2609/2712 31006KT 9999 FEW040"
	afterLabel = "after the window"
)

// reportsAt are the METAR and the TAF of the aerodrome itself.
func reportsAt(t *testing.T, now time.Time, metar, taf string) briefing.StationReportInput {
	t.Helper()
	report := tafReport(now, taf)
	parsed, err := weather.SelectLatestMetar(metar, now)
	require.NoError(t, err)
	report.Metar, report.MetarFetchedAt = parsed, now
	return report
}

// atClock is a time of the day of the flights.
func atClock(hour, minute int) time.Time {
	return utcTime(2026, time.December, 26, hour, minute)
}

// evaluateAfterWindow evaluates a quick check whose window ends 1 h after etd.
func evaluateAfterWindow(t *testing.T, etd time.Time, taf string) briefing.EvalResult {
	t.Helper()
	const metar = "METAR LZA1 260900Z 31006KT 9999 FEW040 10/02 Q1013"
	now := utcTime(2026, time.December, 26, 9, 15)
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, reportsAt(t, now, metar, taf)))
	require.NoError(t, err)
	return res
}

func TestEvaluate_HazardsShortlyAfterTheWindowRateAmber(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		etd    time.Time
		change string
		check  string
		want   string
	}{
		"TEMPO from 20 min after": {
			atClock(9, 40), " TEMPO 2611/2613 TSRA", rules.CheckThunderstorm, briefing.RatingAmber,
		},
		"TEMPO from 30 min after": {
			atClock(9, 30), " TEMPO 2611/2613 TSRA", rules.CheckThunderstorm, briefing.RatingAmber,
		},
		"TEMPO from 31 min after": {
			atClock(9, 29), " TEMPO 2611/2613 TSRA", rules.CheckThunderstorm, briefing.RatingGreen,
		},
		"TEMPO of freezing rain": {
			atClock(9, 40), " TEMPO 2611/2613 FZRA", rules.CheckFreezingPrecip, briefing.RatingAmber,
		},
		"FM with a wind over the red limit": {
			atClock(9, 40), " FM261050 31030KT 9999 FEW040", rules.CheckSurfaceWind, briefing.RatingAmber,
		},
		"FM with a gust over the red crosswind limit": {
			atClock(9, 40), " FM261050 04008G18KT 9999 FEW040", rules.CheckCrosswind, briefing.RatingAmber,
		},
		"FM with a ceiling below the legal limit": {
			atClock(9, 40), " FM261050 31006KT 9999 OVC004", rules.CheckCeiling, briefing.RatingAmber,
		},
		"BECMG to fog": {
			atClock(10, 0), " BECMG 2611/2612 0400 FG", rules.CheckVisibility, briefing.RatingAmber,
		},
		"BECMG to fog which an FM ends": {
			atClock(10, 0), " BECMG 2611/2612 0400 FG FM261130 31006KT CAVOK", rules.CheckVisibility,
			briefing.RatingAmber,
		},
		"BECMG to a strong wind": {
			atClock(10, 0), " BECMG 2611/2612 32030KT", rules.CheckSurfaceWind, briefing.RatingAmber,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAfterWindow(t, tc.etd, calmTaf+tc.change)
			finding := findCheck(t, res.Findings, "LZA1", tc.check)
			assert.Equal(t, tc.want, *finding.Rating, name)
			if tc.want == briefing.RatingAmber {
				assert.Contains(t, finding.Reason, afterLabel, name)
				assert.NotEmpty(t, finding.InputIDs, name)
				assert.NotNil(t, finding.StaleAt, name)
				assert.False(t, finding.ExceedsRed, name)
			}
		})
	}
}

func TestEvaluate_HazardsOfMetarTrendsShortlyAfterTheWindowRateAmber(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 10, 5), utcTime(2026, time.December, 26, 10, 0)
	const metar = "METAR LZA1 261000Z 31006KT 9999 FEW040 10/02 Q1013 "

	for trend, check := range map[string]string{
		"BECMG FM1100 0400 FG":        rules.CheckVisibility,
		"BECMG FM1100 TL1200 32030KT": rules.CheckSurfaceWind,
		"TEMPO FM1120 TSRA":           rules.CheckThunderstorm,
	} {
		t.Run(trend, func(t *testing.T) {
			t.Parallel()

			res, err := evaluateChecked(t, quickCheckAt(t, now, etd, reportsAt(t, now, metar+trend, calmTaf)))
			require.NoError(t, err)
			finding := findCheck(t, res.Findings, "LZA1", check)
			assert.Equal(t, briefing.RatingAmber, *finding.Rating, trend)
			assert.Contains(t, finding.Reason, afterLabel, trend)
			assert.Contains(t, finding.Reason, "LZA1 METAR", trend)
		})
	}
}

func TestEvaluate_OnlyRedConditionsCountAfterTheWindow(t *testing.T) {
	t.Parallel()

	etd := utcTime(2026, time.December, 26, 9, 40)
	without := evaluateAfterWindow(t, etd, calmTaf)

	for name, change := range map[string]string{
		"amber wind":             " FM261050 31018KT 9999 FEW040",
		"amber cloud":            " FM261050 31006KT 9999 BKN020",
		"unreadable wind":        " FM261050 /////KT 9999 FEW040",
		"PROB30":                 " PROB30 2611/2613 TSRA",
		"hazard without a check": " TEMPO 2611/2613 GR",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := evaluateAfterWindow(t, etd, calmTaf+change)
			for _, want := range without.Findings {
				got := findCheck(t, res.Findings, "LZA1", *want.CheckCode)
				assert.Equal(t, *want.Rating, *got.Rating, "%s %s", name, *want.CheckCode)
				assert.Equal(t, want.StaleAt, got.StaleAt, "%s %s", name, *want.CheckCode)
				assert.Len(t, got.InputIDs, len(want.InputIDs), "%s %s", name, *want.CheckCode)
			}
			assert.Equal(t, notCheckedText(without), notCheckedText(res), name)
		})
	}
}

func TestEvaluate_HazardsAfterTheArrivalWindowDoNotCount(t *testing.T) {
	t.Parallel()

	in := routeInput(t, windGreen, windGreen, noAlternate)
	// the departure window ends at 1100Z, the one of the destination at 1200Z
	for i, icao := range []string{"LZX1", "LZX2"} {
		taf := "TAF " + icao + " 260800Z 2609/2618 " + windGreen + " CAVOK"
		change := " TEMPO 2611/2613 TSRA"
		if icao == "LZX2" {
			change = " TEMPO 2612/2614 TSRA"
		}
		briefing.TafReportForTest(&in.Aerodromes[i].Stations[0], taf+change, in.NowUTC)
	}

	res, err := evaluateChecked(t, in)
	require.NoError(t, err)

	assert.Equal(t, briefing.RatingAmber,
		*findCheck(t, res.Findings, "LZX1", rules.CheckThunderstorm).Rating)
	assert.Equal(t, briefing.RatingGreen,
		*findCheck(t, res.Findings, "LZX2", rules.CheckThunderstorm).Rating)
}

func TestEvaluate_TheWindAfterTheWindowKeepsTheRunwaysOfTheWindow(t *testing.T) {
	t.Parallel()

	now, etd := utcTime(2026, time.December, 26, 9, 15), atClock(9, 40)
	runway := func(designator string, heading float64) crosswind.Runway {
		rwy := primaryFieldRunways()[0]
		rwy.Designator, rwy.TrueHeading = designator, &heading
		return rwy
	}
	const later = " FM261050 36030KT 9999 FEW040"
	const own = "TAF LZA1 260800Z 2609/2712 31018KT 9999 FEW040"
	const reference = "TAF LZA9 260800Z 2609/2712 31006KT 9999 FEW040"
	// ends before the time after the window does, so that the other TAF counts there
	const short = "TAF LZA1 260800Z 2609/2611 31018KT 9999 FEW040"

	for name, tc := range map[string]struct {
		window, after []briefing.StationReportInput
		source        string
		via           string
	}{
		"the same report": {
			[]briefing.StationReportInput{tafReport(now, own)},
			[]briefing.StationReportInput{tafReport(now, own+later)},
			"LZA1 TAF, FM 1050Z", "",
		},
		"the report of another station": {
			[]briefing.StationReportInput{tafReport(now, short), referenceTafReport(now, reference)},
			[]briefing.StationReportInput{tafReport(now, short), referenceTafReport(now, reference+later)},
			"LZA9 TAF, FM 1050Z", "LZA9",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			crosswindOf := func(reports []briefing.StationReportInput) briefing.Finding {
				in := quickCheckAt(t, now, etd, reports...)
				in.Aerodromes[0].Runways = append(in.Aerodromes[0].Runways, runway("04", 40), runway("22", 220))
				res, err := evaluateChecked(t, in)
				require.NoError(t, err)
				return findCheck(t, res.Findings, "LZA1", rules.CheckCrosswind)
			}
			window, after := crosswindOf(tc.window), crosswindOf(tc.after)

			assert.Equal(t, briefing.RatingAmber, *after.Rating)
			assert.Contains(t, after.Reason, "(after the window) ("+tc.source+")")
			// the chosen runway, its components and every runway end stay those of the window, and the row names the
			// station which decides after it
			if tc.via != "" {
				assert.Equal(t, tc.via, after.Values["via_station"])
				for _, key := range []string{"via_station", "distance_nm", "elev_diff_ft"} {
					delete(after.Values, key)
				}
			}
			assert.Equal(t, window.Values, after.Values)
		})
	}
}

func TestEvaluate_ConditionsAfterTheWindowLeaveAnUnknownCheckUnknown(t *testing.T) {
	t.Parallel()

	now, etd := atClock(9, 15), atClock(12, 30)
	own := tafReport(now, "TAF LZA1 260800Z 2609/2612 31006KT CAVOK TEMPO 2612/2613 31006KT VCTS")
	later := referenceTafReport(now, "TAF LZA9 260800Z 2614/2714 31006KT 0400 FG FZRA OVC002")

	alone, err := evaluateChecked(t, quickCheckAt(t, now, etd, own))
	require.NoError(t, err)
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, own, later))
	require.NoError(t, err)

	unknown := 0
	for _, check := range alone.Findings {
		if check.CheckCode == nil || *check.Rating != briefing.RatingUnknown {
			continue
		}
		unknown++
		got := findCheck(t, res.Findings, check.Subject, *check.CheckCode)
		assert.Equal(t, briefing.RatingUnknown, *got.Rating, "%s %s", *check.CheckCode, got.Reason)
	}
	assert.NotZero(t, unknown)
}

func TestEvaluate_AfterTheWindowOnlyAWorseConditionAddsItsReport(t *testing.T) {
	t.Parallel()

	now, etd := atClock(9, 15), atClock(11, 0)
	own := tafReport(now, "TAF LZA1 260800Z 2609/2712 31006KT 9999 TSRA BKN020")
	later := referenceTafReport(now, "TAF LZA9 260800Z 2612/2615 31006KT 9999 TSRA BKN020")

	alone, err := evaluateChecked(t, quickCheckAt(t, now, etd, own))
	require.NoError(t, err)
	res, err := evaluateChecked(t, quickCheckAt(t, now, etd, own, later))
	require.NoError(t, err)

	want := findCheck(t, alone.Findings, "LZA1", rules.CheckThunderstorm)
	got := findCheck(t, res.Findings, "LZA1", rules.CheckThunderstorm)
	require.Equal(t, briefing.RatingRed, *got.Rating, got.Reason)
	assert.Len(t, got.InputIDs, len(want.InputIDs))
	assert.Equal(t, want.StaleAt, got.StaleAt)
}
