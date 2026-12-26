package daylight_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
)

func quickCheckDaylight(ad daylight.Aerodrome, etd time.Time) daylight.EvalResult {
	return daylight.Evaluate(daylight.EvalInput{
		FlightKind: daylight.FlightKindQuickCheck, Dep: ad, ETD: etd, ETDBeforeMin: 15, ETDAfterMin: 60,
		SunsetGreenMarginMin: 30,
	})
}

func TestEvaluate_DaylightAcrossMidnightUTC(t *testing.T) {
	t.Parallel()

	// local noon is about 00:00Z near the date line and about 04:00Z is evening far in the west
	for _, tc := range []struct {
		name string
		lon  float64
		etd  time.Time
		want string
	}{
		{name: "morning before 00:00Z", lon: 150, etd: time.Date(2026, 3, 9, 22, 0, 0, 0, time.UTC), want: daylight.RatingGreen},
		{name: "window over 00:00Z", lon: 150, etd: time.Date(2026, 3, 9, 23, 45, 0, 0, time.UTC), want: daylight.RatingGreen},
		{name: "date line", lon: 179.9, etd: time.Date(2026, 3, 9, 23, 45, 0, 0, time.UTC), want: daylight.RatingGreen},
		{name: "date line west", lon: -179.9, etd: time.Date(2026, 3, 10, 0, 10, 0, 0, time.UTC), want: daylight.RatingGreen},
		{name: "evening after 00:00Z", lon: -100, etd: time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), want: daylight.RatingAmber},
		{name: "night in the east", lon: 150, etd: time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC), want: daylight.RatingRed},
		{name: "night in the west", lon: -100, etd: time.Date(2026, 3, 10, 6, 0, 0, 0, time.UTC), want: daylight.RatingRed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := quickCheckDaylight(daylight.Aerodrome{ICAO: "LZA1", Lat: 10, Lon: tc.lon}, tc.etd)
			assert.Equal(t, tc.want, res.Rating, res.Reason)
		})
	}

	// a night between departure and arrival which share the UTC date
	west := daylight.Aerodrome{ICAO: "LZA1", Lat: 10, Lon: 179}
	east := daylight.Aerodrome{ICAO: "LZA2", Lat: 10, Lon: -179}
	etd := time.Date(2026, 3, 10, 2, 0, 0, 0, time.UTC)
	eta := time.Date(2026, 3, 10, 22, 0, 0, 0, time.UTC)
	res := daylight.Evaluate(daylight.EvalInput{
		FlightKind: daylight.FlightKindRoute, Dep: west, Arr: &east, ETD: etd, ETA: &eta, SunsetGreenMarginMin: 30,
	})
	assert.Equal(t, daylight.RatingRed, res.Rating, res.Reason)
}

// in Austria no daylight crosses 00:00Z, so the solar day of the UTC date is the one which is checked.
func TestEvaluate_DaylightInAustriaUsesTheUTCDate(t *testing.T) {
	t.Parallel()

	for _, ad := range []daylight.Aerodrome{
		{ICAO: "LZA1", Lat: 46.4, Lon: 9.5},
		{ICAO: "LZA2", Lat: 46.4, Lon: 17.2},
		{ICAO: "LZA3", Lat: 49.0, Lon: 9.5},
		{ICAO: "LZA4", Lat: 49.0, Lon: 17.2},
	} {
		for at := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC); at.Year() == 2026; at = at.Add(time.Hour) {
			res := quickCheckDaylight(ad, at)
			dep, err := daylight.ComputeSunTimes(ad.Lat, ad.Lon, res.DepTime)
			require.NoError(t, err)
			arr, err := daylight.ComputeSunTimes(ad.Lat, ad.Lon, res.ArrTime)
			require.NoError(t, err)
			require.Equal(t, dep, res.DepSun, "%s %s", ad.ICAO, at)
			require.Equal(t, arr, res.ArrSun, "%s %s", ad.ICAO, at)
		}
	}

	// a landing late in the evening is after ECET, not before the BCMT of the next day
	eta := time.Date(2026, 12, 26, 23, 30, 0, 0, time.UTC)
	res := daylight.Evaluate(daylight.EvalInput{
		FlightKind: daylight.FlightKindRoute, Dep: daylight.Aerodrome{ICAO: "LZA1", Lat: 47.5, Lon: 15},
		Arr: &daylight.Aerodrome{ICAO: "LZA2", Lat: 47.2, Lon: 14},
		ETD: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC), ETA: &eta, SunsetGreenMarginMin: 30,
	})
	assert.Equal(t, daylight.RatingRed, res.Rating)
	assert.Equal(t, "Landing 2330Z is after ECET (1555Z) at LZA2", res.Reason)
	assert.Equal(t, -491, res.MarginBeforeSunsetMin)
	assert.Equal(t, -455, res.MarginBeforeECETMin)
	assert.Equal(t, "491 min after sunset", res.MarginDisplay)
}
