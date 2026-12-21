package daylight_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func loadTestRules(t *testing.T) *rules.Rules {
	t.Helper()
	loaded, err := rules.Load()
	require.NoError(t, err)
	return loaded
}

func TestComputeSunTimes_SolsticesAndEquinoxes(t *testing.T) {
	t.Parallel()

	alpha := daylight.Aerodrome{ICAO: "LZA1", Lat: 47.5000, Lon: 15.0000}
	bravo := daylight.Aerodrome{ICAO: "LZA2", Lat: 47.2000, Lon: 14.0000}
	charlie := daylight.Aerodrome{ICAO: "LZA3", Lat: 47.8000, Lon: 13.5000}

	t.Run("winter solstice", func(t *testing.T) {
		t.Parallel()
		st, err := daylight.ComputeSunTimes(alpha.Lat, alpha.Lon, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 12, 21, 6, 8, 51, 0, time.UTC), st.BCMT)
		assert.Equal(t, time.Date(2026, 12, 21, 6, 44, 51, 0, time.UTC), st.Sunrise)
		assert.Equal(t, time.Date(2026, 12, 21, 15, 11, 16, 0, time.UTC), st.Sunset)
		assert.Equal(t, time.Date(2026, 12, 21, 15, 47, 15, 0, time.UTC), st.ECET)
		assert.Equal(t, "0609Z", st.BCMTDisplay)
		assert.Equal(t, "0645Z", st.SunriseDisplay)
		assert.Equal(t, "1511Z", st.SunsetDisplay)
		assert.Equal(t, "1547Z", st.ECETDisplay)
	})

	t.Run("summer solstice two airfields", func(t *testing.T) {
		t.Parallel()
		stA, err := daylight.ComputeSunTimes(alpha.Lat, alpha.Lon, time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC))
		require.NoError(t, err)
		assert.Equal(t, "0223Z", stA.BCMTDisplay)
		assert.Equal(t, "0303Z", stA.SunriseDisplay)
		assert.Equal(t, "1900Z", stA.SunsetDisplay)
		assert.Equal(t, "1941Z", stA.ECETDisplay)

		stB, err := daylight.ComputeSunTimes(bravo.Lat, bravo.Lon, time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC))
		require.NoError(t, err)
		assert.Equal(t, "0228Z", stB.BCMTDisplay)
		assert.Equal(t, "0308Z", stB.SunriseDisplay)
		assert.Equal(t, "1903Z", stB.SunsetDisplay)
		assert.Equal(t, "1943Z", stB.ECETDisplay)
	})

	t.Run("mid december western airfield", func(t *testing.T) {
		t.Parallel()
		stC, err := daylight.ComputeSunTimes(charlie.Lat, charlie.Lon, time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC))
		require.NoError(t, err)
		assert.Equal(t, "0613Z", stC.BCMTDisplay)
		assert.Equal(t, "0649Z", stC.SunriseDisplay)
		assert.Equal(t, "1514Z", stC.SunsetDisplay)
		assert.Equal(t, "1550Z", stC.ECETDisplay)
	})
}

func TestComputeSunTimes_Errors(t *testing.T) {
	t.Parallel()

	date := time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC)

	t.Run("polar day", func(t *testing.T) {
		t.Parallel()
		_, err := daylight.ComputeSunTimes(78.22, 15.65, date)
		require.Error(t, err)
		assert.ErrorIs(t, err, daylight.ErrPolarSingularity)
	})

	t.Run("polar night", func(t *testing.T) {
		t.Parallel()
		_, err := daylight.ComputeSunTimes(78.22, 15.65, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
		require.Error(t, err)
		assert.ErrorIs(t, err, daylight.ErrPolarSingularity)
	})

	t.Run("invalid coordinates", func(t *testing.T) {
		t.Parallel()
		invalidCoords := [][2]float64{
			{91, 10},
			{-91, 10},
			{47, 181},
			{47, -181},
			{math.NaN(), 10},
			{47, math.Inf(1)},
		}
		for _, pair := range invalidCoords {
			_, err := daylight.ComputeSunTimes(pair[0], pair[1], date)
			require.Error(t, err)
			assert.ErrorIs(t, err, daylight.ErrInvalidCoordinates)
		}
	})

	t.Run("zero date", func(t *testing.T) {
		t.Parallel()
		_, err := daylight.ComputeSunTimes(47.5000, 15.0000, time.Time{})
		require.Error(t, err)
		assert.ErrorIs(t, err, daylight.ErrInvalidDate)
	})
}

func TestEvaluate_GoldenCases(t *testing.T) {
	t.Parallel()

	r := loadTestRules(t)
	sunsetMargin := r.DaylightSunsetMarginMin()

	alpha := daylight.Aerodrome{ICAO: "LZA1", Lat: 47.5000, Lon: 15.0000}
	bravo := daylight.Aerodrome{ICAO: "LZA2", Lat: 47.2000, Lon: 14.0000}
	charlie := daylight.Aerodrome{ICAO: "LZA3", Lat: 47.8000, Lon: 13.5000}
	delta := daylight.Aerodrome{ICAO: "LZA4", Lat: 47.6000, Lon: 14.2000}
	echo := daylight.Aerodrome{ICAO: "LZA5", Lat: 47.6000, Lon: 14.8000}

	t.Run("winter solstice landing within 30m of sunset yields amber", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 21, 14, 46, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &alpha,
			ETD:                  time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingAmber, res.Rating)
		assert.Equal(t, daylight.BasisPersonal, res.Basis)
		assert.Equal(t, 25, res.MarginBeforeSunsetMin)
		assert.InDelta(t, 25.27, res.MarginBeforeSunsetMinRaw, 0.02)
		assert.Contains(t, res.Reason, "Landing 1446Z is 25 min before sunset (1511Z)")
	})

	t.Run("winter solstice landing after ECET yields red legal", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 21, 15, 52, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &alpha,
			ETD:                  time.Date(2026, 12, 21, 14, 30, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingRed, res.Rating)
		assert.Equal(t, daylight.BasisLegal, res.Basis)
		assert.Equal(t, "Landing 1552Z is after ECET (1547Z) at LZA1", res.Reason)
	})

	t.Run("summer solstice mid-afternoon yields green", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 6, 21, 14, 0, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &bravo,
			ETD:                  time.Date(2026, 6, 21, 13, 0, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingGreen, res.Rating)
		assert.Equal(t, daylight.BasisPersonal, res.Basis)
		assert.Equal(t, 303, res.MarginBeforeSunsetMin)
		assert.Equal(t, "5 h 3 min before sunset", res.MarginDisplay)
	})

	t.Run("early winter departure before BCMT yields red legal", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 7, 15, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &charlie,
			ETD:                  time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingRed, res.Rating)
		assert.Equal(t, daylight.BasisLegal, res.Basis)
		assert.Equal(t, "Departure 0600Z is before BCMT (0606Z) at LZA1", res.Reason)
	})

	t.Run("civil twilight between sunset and ECET yields amber with callout", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 16, 15, 27, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &charlie,
			ETD:                  time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingAmber, res.Rating)
		assert.Equal(t, daylight.BasisPersonal, res.Basis)
		assert.True(t, res.InCivilTwilight)
		assert.Equal(t, 23, res.MarginBeforeECETMin)
		assert.Equal(
			t,
			"Landing 1527Z is 12 min after sunset (1514Z), 23 min before ECET (1550Z); civil twilight",
			res.Reason,
		)
	})

	t.Run("quick check exact 30m sunset margin boundary", func(t *testing.T) {
		t.Parallel()
		resGreen := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindQuickCheck,
			Dep:                  alpha,
			ETD:                  time.Date(2026, 12, 21, 13, 41, 0, 0, time.UTC),
			ETDBeforeMin:         15,
			ETDAfterMin:          60,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingGreen, resGreen.Rating)
		assert.Equal(t, 30, resGreen.MarginBeforeSunsetMin)

		resAmber := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindQuickCheck,
			Dep:                  alpha,
			ETD:                  time.Date(2026, 12, 21, 13, 42, 0, 0, time.UTC),
			ETDBeforeMin:         15,
			ETDAfterMin:          60,
			SunsetGreenMarginMin: sunsetMargin,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingAmber, resAmber.Rating)
		assert.Equal(t, 29, resAmber.MarginBeforeSunsetMin)
		assert.Equal(t, "Landing 1442Z is 29 min before sunset (1511Z)", resAmber.Reason)
	})

	t.Run("route alternate daylight and seed stale_at", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 26, 14, 46, 0, 0, time.UTC)
		etaAlt := time.Date(2026, 12, 26, 14, 48, 0, 0, time.UTC)
		seedValidTo := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)

		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &delta,
			Alt:                  &echo,
			ETD:                  time.Date(2026, 12, 26, 13, 50, 0, 0, time.UTC),
			ETA:                  &eta,
			ETAAlt:               &etaAlt,
			SunsetGreenMarginMin: sunsetMargin,
			SeedValidTo:          &seedValidTo,
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		wantStale := time.Date(2027, 1, 20, 23, 59, 59, 0, time.UTC)
		assert.Equal(t, daylight.RatingGreen, res.Rating)
		assert.Equal(t, 31, res.MarginBeforeSunsetMin)
		require.NotNil(t, res.StaleAt)
		assert.Equal(t, wantStale, *res.StaleAt)

		require.NotNil(t, res.Alternate)
		assert.Equal(t, daylight.RatingAmber, res.Alternate.Rating)
		assert.Equal(t, 26, res.Alternate.MarginBeforeSunsetMin)
		assert.Equal(t, "Landing 1448Z is 26 min before sunset (1514Z)", res.Alternate.Reason)
		require.NotNil(t, res.Alternate.StaleAt)
		assert.Equal(t, wantStale, *res.Alternate.StaleAt)
	})
}

func TestEvaluate_RulesSingleSourceOfTruthAndFailClosed(t *testing.T) {
	t.Parallel()

	alpha := daylight.Aerodrome{ICAO: "LZA1", Lat: 47.5000, Lon: 15.0000}
	eta := time.Date(2026, 12, 21, 14, 36, 0, 0, time.UTC)

	t.Run("missing sunset green margin fails closed without hardcoded fallback", func(t *testing.T) {
		t.Parallel()
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:  daylight.FlightKindRoute,
			Dep:         alpha,
			Arr:         &alpha,
			ETD:         time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC),
			ETA:         &eta,
			TimeDisplay: daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingUnknown, res.Rating)
		assert.NotEmpty(t, res.MissingReason)
	})

	t.Run("changing daylight green_default in rules flips rating", func(t *testing.T) {
		t.Parallel()
		baseRules := loadTestRules(t)
		resBase := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &alpha,
			ETD:                  time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: baseRules.DaylightSunsetMarginMin(),
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingGreen, resBase.Rating)

		customYAML := strings.Replace(
			customDaylightRulesYAML(),
			"green_default: 30.0",
			"green_default: 45.0",
			1,
		)
		strictRules, err := rules.Parse([]byte(customYAML))
		require.NoError(t, err)

		resStrict := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &alpha,
			ETD:                  time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: strictRules.DaylightSunsetMarginMin(),
			TimeDisplay:          daylight.TimeDisplayUTC,
		})
		assert.Equal(t, daylight.RatingAmber, resStrict.Rating)
	})
}

func TestEvaluate_EdgeCases(t *testing.T) {
	t.Parallel()

	sunsetMargin := loadTestRules(t).DaylightSunsetMarginMin()
	alpha := daylight.Aerodrome{ICAO: "LZA1", Lat: 47.5000, Lon: 15.0000}

	t.Run("missing ETD returns unknown", func(t *testing.T) {
		t.Parallel()
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindQuickCheck,
			Dep:                  alpha,
			SunsetGreenMarginMin: sunsetMargin,
		})
		assert.Equal(t, daylight.RatingUnknown, res.Rating)
		assert.NotEmpty(t, res.MissingReason)
	})

	t.Run("polar coordinates return unknown", func(t *testing.T) {
		t.Parallel()
		polar := daylight.Aerodrome{ICAO: "LZZP", Lat: 78.22, Lon: 15.65}
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindQuickCheck,
			Dep:                  polar,
			ETD:                  time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC),
			ETDBeforeMin:         15,
			ETDAfterMin:          60,
			SunsetGreenMarginMin: sunsetMargin,
		})
		assert.Equal(t, daylight.RatingUnknown, res.Rating)
	})

	t.Run("inverted arrival before departure returns unknown", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &alpha,
			ETD:                  time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
		})
		assert.Equal(t, daylight.RatingUnknown, res.Rating)
		assert.Equal(t, "arrival time precedes departure time", res.MissingReason)
	})

	t.Run("overnight crossing yields red", func(t *testing.T) {
		t.Parallel()
		eta := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		res := daylight.Evaluate(daylight.EvalInput{
			FlightKind:           daylight.FlightKindRoute,
			Dep:                  alpha,
			Arr:                  &alpha,
			ETD:                  time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC),
			ETA:                  &eta,
			SunsetGreenMarginMin: sunsetMargin,
		})
		assert.Equal(t, daylight.RatingRed, res.Rating)
		assert.Equal(t, daylight.BasisLegal, res.Basis)
	})

	t.Run("local time formatting", func(t *testing.T) {
		t.Parallel()
		loc, err := time.LoadLocation("Europe/Vienna")
		require.NoError(t, err)
		formatted := daylight.FormatDisplay(
			time.Date(2026, 12, 21, 15, 11, 0, 0, time.UTC),
			daylight.TimeDisplayLocal,
			loc,
		)
		assert.Equal(t, "1511Z (1611 LT)", formatted)
	})
}

func customDaylightRulesYAML() string {
	return `---
schema_version: 1
version: "1.0.0"
jurisdiction: AT
defaults:
  etd_before_min: 15
  etd_after_min: 60
  reference_max_distance_nm: 25.0
  reference_max_elev_diff_ft: 1500
  aircraft_crosswind_red_margin_kt: 3.0
  metar_stale_after_min: 90
checks:
  - code: ceiling
    unit: ft
    direction: higher_is_better
    green_default: 2500.0
    red_limit: 1500.0
    red_basis: legal
  - code: visibility
    unit: km
    direction: higher_is_better
    green_default: 8.0
    red_limit: 5.0
    red_basis: legal
  - code: crosswind
    unit: kt
    direction: lower_is_better
    green_default: 10.0
    red_basis: aircraft
  - code: tailwind
    unit: kt
    direction: lower_is_better
    green_default: 5.0
    red_limit: 10.0
    red_basis: safety
  - code: surface_wind
    unit: kt
    direction: lower_is_better
    green_default: 15.0
    red_limit: 25.0
    red_basis: safety
  - code: gust_spread
    unit: kt
    direction: lower_is_better
    green_default: 10.0
    red_limit: 15.0
    red_basis: safety
  - code: dewpoint_spread
    unit: C
    direction: higher_is_better
    green_default: 3.0
  - code: thunderstorm
    unit: categorical
    direction: categorical
    red_basis: safety
  - code: freezing_precip
    unit: categorical
    direction: categorical
    red_basis: aircraft
  - code: daylight
    unit: min
    direction: higher_is_better
    green_default: 30.0
    red_basis: legal
later_features:
  - "NOTAMs"
`
}
