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

// windowResult evaluates a route which departs at 10:00 and whose departure window ends at 11:00.
func windowResult(
	t *testing.T,
	now, arrival time.Time,
	destinationGroups, departureMetar string,
) briefing.EvalResult {
	t.Helper()

	in := routeInput(t, windGreen, windGreen, noAlternate)
	in.NowUTC = now
	in.Aerodromes[1].TargetTime = arrival
	for i, reports := range [][2]string{
		{departureMetar, "TAF LZX1 260800Z 2609/2618 27006KT CAVOK"},
		{"", "TAF LZX2 260800Z 2609/2618 27006KT CAVOK" + destinationGroups},
	} {
		ad := &in.Aerodromes[i]
		station := weather.Station{ICAO: ad.Aerodrome.ICAO, ElevationFt: 1000, Reports: []string{"metar", "taf"}}
		ad.Stations = []briefing.StationReportInput{makeStationReport(
			t, station, weather.StationCategoryOwn, 0, 0, 0, now, reports[0], reports[1])}
	}
	res, err := briefing.EvaluateWithWindowsForTest(in)
	require.NoError(t, err)
	return res
}

func TestRouteWindows_CoreWindowOfAnArrival(t *testing.T) {
	t.Parallel()

	// an arrival at 11:30 has the window 10:30 to 12:30 and the core window 11:00 to 12:00
	visibility := func(groups string) string {
		res := windowResult(t, utcTime(2026, time.December, 26, 9, 30), utcTime(2026, time.December, 26, 11, 30),
			groups, "")
		return *findCheck(t, res.Findings, "LZX2", rules.CheckVisibility).Rating
	}

	assert.Equal(t, briefing.RatingRed, visibility(" TEMPO 2611/2612 3000"), "inside the core window")
	assert.Equal(t, briefing.RatingAmber, visibility(" TEMPO 2612/2613 3000"), "only in the outer window")
}

func TestRouteWindows_EndedDepartureWindowBarsGreenEverywhere(t *testing.T) {
	t.Parallel()

	ratings := func(now time.Time, metar string) []string {
		res := windowResult(t, now, utcTime(2026, time.December, 26, 13, 0), "", metar)
		out := []string{res.Overall.Rating}
		for _, ad := range res.Aerodromes {
			out = append(out, ad.Rating.Rating)
		}
		return out
	}

	before := ratings(utcTime(2026, time.December, 26, 9, 15), "METAR LZX1 260900Z 27006KT CAVOK 04/M02 Q1022")
	require.Equal(t, []string{briefing.RatingGreen, briefing.RatingGreen, briefing.RatingGreen}, before)
	// the arrival at 13:00 is still ahead
	after := ratings(utcTime(2026, time.December, 26, 11, 30), "METAR LZX1 261120Z 27006KT CAVOK 04/M02 Q1022")
	assert.NotContains(t, after, briefing.RatingGreen)
}
