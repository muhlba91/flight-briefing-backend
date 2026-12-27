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

// windCase is a quick check on 26 December with one own station. Times are minutes of the day in UTC.
type windCase struct {
	metar, taf                      string
	now, from, to, coreFrom, coreTo int
	minima                          func(*briefing.MinimaInput)
}

// evaluateWind evaluates a windCase with a confirmed aircraft.
func evaluateWind(t *testing.T, c windCase) briefing.EvalResult {
	t.Helper()
	at := func(minute int) time.Time { return utcTime(2026, time.December, 26, 0, minute) }
	station := weather.Station{ICAO: "LZA1", ElevationFt: 800, Reports: []string{"taf"}}
	if c.metar != "" {
		station.Reports = []string{"metar", "taf"}
	}
	minima := defaultMinima()
	if c.minima != nil {
		c.minima(&minima)
	}
	res, err := evaluateChecked(t, briefing.EvalInput{
		NowUTC: at(c.now), FlightKind: briefing.FlightKindQuickCheck, ETD: at(c.from),
		TimeDisplay: "utc", Seed: validSeed(), Minima: minima, Aircraft: confirmedAircraft(17),
		Aerodromes: []briefing.AerodromeEvalInput{{
			Role: briefing.RoleQuickCheck, Aerodrome: primaryFieldRef(), Runways: primaryFieldRunways(),
			TargetTime: at(c.from), WindowStart: at(c.from), WindowEnd: at(c.to),
			CoreStart: at(c.coreFrom), CoreEnd: at(c.coreTo),
			Stations: []briefing.StationReportInput{
				makeStationReport(t, station, weather.StationCategoryOwn, 0, 0, 0, at(c.now), c.metar, c.taf),
			},
		}},
		Rules: loadTestRules(t),
	})
	require.NoError(t, err)
	return res
}

// midday is a windCase of the TAF from 12:30 to 13:30.
func midday(groups string) windCase {
	return windCase{
		taf: "TAF LZA1 260800Z 2609/2621 " + groups,
		now: 9*60 + 15, from: 12*60 + 30, to: 13*60 + 30, coreFrom: 12*60 + 30, coreTo: 13*60 + 30,
	}
}

func windRating(t *testing.T, res briefing.EvalResult, check string) string {
	t.Helper()
	finding := findCheck(t, res.Findings, "LZA1", check)
	require.NotNil(t, finding.Rating)
	return *finding.Rating
}

// TestEvaluate_WindDuringNestedBecmg keeps the wind of a change which a later, shorter change ends.
func TestEvaluate_WindDuringNestedBecmg(t *testing.T) {
	t.Parallel()

	res := evaluateWind(t, midday("31006KT CAVOK BECMG 2610/2614 31031KT CAVOK BECMG 2611/2612 31008KT CAVOK"))

	assert.Equal(t, briefing.RatingAmber, windRating(t, res, rules.CheckSurfaceWind))
	assert.Equal(t, briefing.RatingAmber, res.Overall.Rating)
}

// TestEvaluate_WindAfterBecmgAtInstantCore rates the settled wind when the core is only the end of the window.
// The app builds no window of this shape.
func TestEvaluate_WindAfterBecmgAtInstantCore(t *testing.T) {
	t.Parallel()

	c := midday("31006KT CAVOK BECMG 2611/2613 31031KT CAVOK")
	c.from, c.to, c.coreFrom, c.coreTo = 12*60, 13*60, 13*60, 13*60

	assert.Equal(t, briefing.RatingRed, windRating(t, evaluateWind(t, c), rules.CheckSurfaceWind))
}

func TestEvaluate_HazardousOrMissingTafWind(t *testing.T) {
	t.Parallel()

	fmWindow := midday("31006KT CAVOK FM261200 /////KT CAVOK")
	fmWindow.from, fmWindow.to = 11*60+45, 13*60
	fmWindow.coreFrom, fmWindow.coreTo = fmWindow.from, fmWindow.to
	noGustSpread := midday("31006G09KT CAVOK")
	noGustSpread.minima = func(m *briefing.MinimaInput) { m.Data.GustSpreadGreenMaxKt = 0 }
	noSurfaceWind := midday("31006KT CAVOK")
	noSurfaceWind.minima = func(m *briefing.MinimaInput) { m.Data.SurfaceWindGreenMaxKt = 0 }

	for name, tc := range map[string]struct {
		c             windCase
		check, rating string
	}{
		"zero personal gust spread":  {noGustSpread, rules.CheckGustSpread, briefing.RatingAmber},
		"zero personal surface wind": {noSurfaceWind, rules.CheckSurfaceWind, briefing.RatingAmber},
		"unreadable TEMPO wind": {
			midday("31006KT CAVOK TEMPO 2611/2614 /////KT"), rules.CheckSurfaceWind, briefing.RatingPurple,
		},
		"unreadable FM wind": {fmWindow, rules.CheckSurfaceWind, briefing.RatingPurple},
		"two winds":          {midday("31006G24KT 31022KT CAVOK"), rules.CheckGustSpread, briefing.RatingRed},
		"gust without speed": {midday("240//G48KT CAVOK"), rules.CheckSurfaceWind, briefing.RatingRed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.rating, windRating(t, evaluateWind(t, tc.c), tc.check))
		})
	}
}

func TestEvaluate_UnreadableMetarTrendWind(t *testing.T) {
	t.Parallel()

	for _, trend := range []string{"TEMPO ///04KT", "TEMPO /////KT", "BECMG ///04KT"} {
		t.Run(trend, func(t *testing.T) {
			t.Parallel()

			res := evaluateWind(t, windCase{
				metar: "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022 " + trend,
				taf:   "TAF LZA1 260800Z 2609/2621 31006KT CAVOK",
				now:   9*60 + 15, from: 9*60 + 30, to: 10*60 + 30, coreFrom: 9*60 + 30, coreTo: 10*60 + 30,
			})

			assert.Equal(t, briefing.RatingPurple, windRating(t, res, rules.CheckSurfaceWind))
		})
	}
}

func TestEvaluate_TafWithoutWindGroupIsNeverGreen(t *testing.T) {
	t.Parallel()

	res := evaluateWind(t, windCase{
		metar: "METAR LZA1 260900Z 31006KT CAVOK 04/M02 Q1022",
		taf:   "TAF LZA1 260800Z 2609/2621 CAVOK",
		now:   9*60 + 15, from: 9*60 + 30, to: 10*60 + 30, coreFrom: 9*60 + 30, coreTo: 10*60 + 30,
	})

	for _, check := range []string{rules.CheckSurfaceWind, rules.CheckGustSpread, rules.CheckCrosswind} {
		assert.NotEqual(t, briefing.RatingGreen, windRating(t, res, check), check)
	}
}
