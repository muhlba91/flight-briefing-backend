package weather_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func TestGreatCircleDistanceAndBearing(t *testing.T) {
	t.Parallel()

	// synthetic aerodrome and station geometry
	dist1 := weather.GreatCircleDistanceNM(47.5000, 14.5000, 47.6200, 14.7000)
	brg1 := weather.InitialBearingDeg(47.5000, 14.5000, 47.6200, 14.7000)
	assert.InDelta(t, 10.84, dist1, 0.15)
	assert.Equal(t, 48, brg1)

	dist2 := weather.GreatCircleDistanceNM(47.5000, 14.5000, 47.2000, 15.3000)
	brg2 := weather.InitialBearingDeg(47.5000, 14.5000, 47.2000, 15.3000)
	assert.InDelta(t, 37.19, dist2, 0.15)
	assert.Equal(t, 119, brg2)

	dist3 := weather.GreatCircleDistanceNM(47.5000, 14.5000, 47.4000, 13.5000)
	brg3 := weather.InitialBearingDeg(47.5000, 14.5000, 47.4000, 13.5000)
	assert.InDelta(t, 41.04, dist3, 0.15)
	assert.Equal(t, 262, brg3)
}

func TestSelectStations_PinsAndAutomaticFallback(t *testing.T) {
	t.Parallel()

	r, err := rules.Load()
	require.NoError(t, err)
	maxDist := r.ReferenceMaxDistanceNM()
	maxElev := r.ReferenceMaxElevDiffFt()

	ad := weather.AerodromeRef{
		ICAO:        "LZA2",
		Lat:         47.5000,
		Lon:         14.5000,
		ElevationFt: 1000,
	}
	catalog := []weather.Station{
		{ICAO: "LZA8", Lat: 47.6200, Lon: 14.7000, ElevationFt: 850, Reports: []string{"metar"}},
		{ICAO: "LZA9", Lat: 47.2000, Lon: 15.3000, ElevationFt: 1600, Reports: []string{"metar", "taf"}},
		{ICAO: "LZA5", Lat: 47.4000, Lon: 13.5000, ElevationFt: 1150, Reports: []string{"metar", "taf"}},
	}

	t.Run("user pins classify reference vs distant proxy with exact distance and bearing", func(t *testing.T) {
		t.Parallel()
		pins := []weather.StationPin{
			{AerodromeICAO: "LZA2", StationICAO: "LZA8", Role: "reference"},
			{AerodromeICAO: "LZA2", StationICAO: "LZA9", Role: "reference"},
			{AerodromeICAO: "LZA2", StationICAO: "LZA5", Role: "reference"},
		}
		sel := weather.SelectStations(ad, pins, catalog, maxDist, maxElev)
		require.Len(t, sel, 3)

		assert.Equal(t, "LZA8", sel[0].Station.ICAO)
		assert.Equal(t, weather.StationCategoryReference, sel[0].Category)
		assert.InDelta(t, 10.84, sel[0].DistanceNM, 0.2)
		assert.Equal(t, 48, sel[0].BearingDeg)
		assert.Equal(t, -150, sel[0].ElevDiffFt)

		assert.Equal(t, "LZA9", sel[1].Station.ICAO)
		assert.Equal(t, weather.StationCategoryDistantProxy, sel[1].Category)
		assert.InDelta(t, 37.19, sel[1].DistanceNM, 0.2)
		assert.Equal(t, 119, sel[1].BearingDeg)
		assert.Equal(t, 600, sel[1].ElevDiffFt)

		assert.Equal(t, "LZA5", sel[2].Station.ICAO)
		assert.Equal(t, weather.StationCategoryDistantProxy, sel[2].Category)
		assert.InDelta(t, 41.04, sel[2].DistanceNM, 0.2)
		assert.Equal(t, 262, sel[2].BearingDeg)
		assert.Equal(t, 150, sel[2].ElevDiffFt)
	})

	t.Run("automatic fallback picks bracketing distant proxies with explicit distance and bearing", func(t *testing.T) {
		t.Parallel()
		distantCatalog := []weather.Station{
			{ICAO: "LZA9", Lat: 47.2000, Lon: 15.3000, ElevationFt: 1600, Reports: []string{"metar", "taf"}},
			{ICAO: "LZA5", Lat: 47.4000, Lon: 13.5000, ElevationFt: 1150, Reports: []string{"metar", "taf"}},
			{ICAO: "LZA7", Lat: 47.1000, Lon: 15.4000, ElevationFt: 1400, Reports: []string{"metar", "taf"}},
		}
		sel := weather.SelectStations(ad, nil, distantCatalog, maxDist, maxElev)
		require.Len(t, sel, 2)

		assert.Equal(t, weather.StationCategoryDistantProxy, sel[0].Category)
		assert.Equal(t, "LZA9", sel[0].Station.ICAO)
		assert.InDelta(t, 37.19, sel[0].DistanceNM, 0.2)
		assert.Equal(t, 119, sel[0].BearingDeg)
		assert.Equal(t, 600, sel[0].ElevDiffFt)

		assert.Equal(t, weather.StationCategoryDistantProxy, sel[1].Category)
		assert.Equal(t, "LZA5", sel[1].Station.ICAO)
		assert.InDelta(t, 41.04, sel[1].DistanceNM, 0.2)
		assert.Equal(t, 262, sel[1].BearingDeg)
		assert.Equal(t, 150, sel[1].ElevDiffFt)

		sep := math.Abs(float64(sel[0].BearingDeg - sel[1].BearingDeg))
		if sep > 180.0 {
			sep = 360.0 - sep
		}
		assert.GreaterOrEqual(t, sep, 90.0)
	})

	t.Run("own station with no reference station still selects bracketing distant proxies", func(t *testing.T) {
		t.Parallel()
		ownAD := weather.AerodromeRef{
			ICAO:        "LZA2",
			Lat:         47.5000,
			Lon:         14.5000,
			ElevationFt: 1000,
			OwnMetar:    true,
		}
		ownAndDistant := []weather.Station{
			{ICAO: "LZA2", Lat: 47.5000, Lon: 14.5000, ElevationFt: 1000, Reports: []string{"metar"}},
			{ICAO: "LZA9", Lat: 47.2000, Lon: 15.3000, ElevationFt: 1600, Reports: []string{"metar", "taf"}},
			{ICAO: "LZA5", Lat: 47.4000, Lon: 13.5000, ElevationFt: 1150, Reports: []string{"metar", "taf"}},
		}
		sel := weather.SelectStations(ownAD, nil, ownAndDistant, maxDist, maxElev)
		require.Len(t, sel, 3)

		assert.Equal(t, "LZA2", sel[0].Station.ICAO)
		assert.Equal(t, weather.StationCategoryOwn, sel[0].Category)
		assert.InDelta(t, 0.0, sel[0].DistanceNM, 1e-9)

		assert.Equal(t, "LZA9", sel[1].Station.ICAO)
		assert.Equal(t, weather.StationCategoryDistantProxy, sel[1].Category)
		assert.InDelta(t, 37.19, sel[1].DistanceNM, 0.2)
		assert.Equal(t, 119, sel[1].BearingDeg)

		assert.Equal(t, "LZA5", sel[2].Station.ICAO)
		assert.Equal(t, weather.StationCategoryDistantProxy, sel[2].Category)
		assert.InDelta(t, 41.04, sel[2].DistanceNM, 0.2)
		assert.Equal(t, 262, sel[2].BearingDeg)
	})

	t.Run("own station with reference station does not add distant proxies", func(t *testing.T) {
		t.Parallel()
		ownAD := weather.AerodromeRef{
			ICAO:        "LZA2",
			Lat:         47.5000,
			Lon:         14.5000,
			ElevationFt: 1000,
			OwnMetar:    true,
		}
		fullCatalog := append([]weather.Station{
			{ICAO: "LZA2", Lat: 47.5000, Lon: 14.5000, ElevationFt: 1000, Reports: []string{"metar"}},
		}, catalog...)
		sel := weather.SelectStations(ownAD, nil, fullCatalog, maxDist, maxElev)
		require.Len(t, sel, 2)
		assert.Equal(t, "LZA2", sel[0].Station.ICAO)
		assert.Equal(t, weather.StationCategoryOwn, sel[0].Category)
		assert.Equal(t, "LZA8", sel[1].Station.ICAO)
		assert.Equal(t, weather.StationCategoryReference, sel[1].Category)
	})
}

func TestEvaluateStationHours_AndMetarStaleAt(t *testing.T) {
	t.Parallel()

	r, err := rules.Load()
	require.NoError(t, err)
	staleAfterMin := r.MetarStaleAfterMin()

	scheduled := weather.Station{
		ICAO:        "LZA1",
		Lat:         47.5000,
		Lon:         15.0000,
		ElevationFt: 1000,
		Hours: weather.StationHours{
			Metar: &weather.MetarHours{
				WinterUTC:   "09:00-ECET",
				SummerUTC:   "06:30-ECET",
				IntervalMin: 60,
			},
		},
	}
	h24 := weather.Station{
		ICAO:        "LZA9",
		Lat:         47.2000,
		Lon:         15.3000,
		ElevationFt: 1600,
		Hours: weather.StationHours{
			Metar: &weather.MetarHours{
				WinterUTC:   "H24",
				IntervalMin: 30,
			},
		},
	}

	t.Run("winter pre-09:00Z not yet available with expected_at", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 19, 6, 30, 0, 0, time.UTC)
		avail := weather.EvaluateStationHours(scheduled, now)
		assert.False(t, avail.IsOpen)
		assert.True(t, avail.NotYetAvailable)
		require.NotNil(t, avail.ExpectedAt)
		assert.Equal(t, time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC), *avail.ExpectedAt)
	})

	t.Run("summer CEST uses 06:30Z opening", func(t *testing.T) {
		t.Parallel()
		beforeOpen := time.Date(2026, 6, 21, 6, 0, 0, 0, time.UTC)
		avail := weather.EvaluateStationHours(scheduled, beforeOpen)
		assert.False(t, avail.IsOpen)
		assert.True(t, avail.NotYetAvailable)
		require.NotNil(t, avail.ExpectedAt)
		assert.Equal(t, time.Date(2026, 6, 21, 6, 30, 0, 0, time.UTC), *avail.ExpectedAt)

		duringOpen := time.Date(2026, 6, 21, 7, 30, 0, 0, time.UTC)
		availOpen := weather.EvaluateStationHours(scheduled, duringOpen)
		assert.True(t, availOpen.IsOpen)
		assert.False(t, availOpen.NotYetAvailable)
	})

	t.Run("stale_at caps at closing ECET for scheduled and issued+staleAfterMin for H24", func(t *testing.T) {
		t.Parallel()
		// winter solstice ECET at synthetic LZA1 (47.5000, 15.0000) is 15:47:15Z
		issuedNearClose := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
		staleSched := weather.MetarStaleAt(scheduled, issuedNearClose, staleAfterMin)
		assert.Equal(t, time.Date(2026, 12, 21, 15, 47, 15, 0, time.UTC), staleSched)

		staleH24 := weather.MetarStaleAt(h24, issuedNearClose, staleAfterMin)
		assert.Equal(t, time.Date(2026, 12, 21, 16, 30, 0, 0, time.UTC), staleH24)

		staleShort := weather.MetarStaleAt(h24, issuedNearClose, 45)
		assert.Equal(t, time.Date(2026, 12, 21, 15, 45, 0, 0, time.UTC), staleShort)
	})

	t.Run("invalid 24:01 clock point rejected while 24:00 is accepted", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

		valid24 := weather.Station{
			ICAO: "LZA3",
			Hours: weather.StationHours{
				Metar: &weather.MetarHours{WinterUTC: "08:00-24:00"},
			},
		}
		availValid := weather.EvaluateStationHours(valid24, now)
		assert.True(t, availValid.IsOpen)
		require.NotNil(t, availValid.ClosesAt)
		assert.Equal(t, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), *availValid.ClosesAt)

		invalid24 := weather.Station{
			ICAO: "LZA4",
			Hours: weather.StationHours{
				Metar: &weather.MetarHours{WinterUTC: "08:00-24:01"},
			},
		}
		availInvalid := weather.EvaluateStationHours(invalid24, now)
		assert.True(t, availInvalid.IsOpen)
		assert.Nil(t, availInvalid.ClosesAt)
	})

	t.Run(
		"overnight window 18:00-02:00 handles open before midnight, open after midnight, closed midday, and stale_at cap",
		func(t *testing.T) {
			t.Parallel()
			overnight := weather.Station{
				ICAO:        "LZA5",
				Lat:         47.5000,
				Lon:         15.0000,
				ElevationFt: 1000,
				Hours: weather.StationHours{
					Metar: &weather.MetarHours{WinterUTC: "18:00-02:00"},
				},
			}

			// 20:00Z is inside today's 18:00 -> next-day 02:00 shift
			evening := time.Date(2026, 12, 19, 20, 0, 0, 0, time.UTC)
			availEvening := weather.EvaluateStationHours(overnight, evening)
			assert.True(t, availEvening.IsOpen)
			assert.False(t, availEvening.NotYetAvailable)
			require.NotNil(t, availEvening.ClosesAt)
			assert.Equal(t, time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC), *availEvening.ClosesAt)

			// 01:00Z is inside the carried-over shift closing at 02:00Z today
			earlyMorning := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)
			availMorning := weather.EvaluateStationHours(overnight, earlyMorning)
			assert.True(t, availMorning.IsOpen)
			assert.False(t, availMorning.NotYetAvailable)
			require.NotNil(t, availMorning.ClosesAt)
			assert.Equal(t, time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC), *availMorning.ClosesAt)

			// 12:00Z is closed and waiting for 18:00Z opening
			midday := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
			availMidday := weather.EvaluateStationHours(overnight, midday)
			assert.False(t, availMidday.IsOpen)
			assert.True(t, availMidday.NotYetAvailable)
			require.NotNil(t, availMidday.ExpectedAt)
			assert.Equal(t, time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC), *availMidday.ExpectedAt)

			// METAR issued at 01:30Z caps stale_at at 02:00Z instead of 03:00Z
			issuedLate := time.Date(2026, 12, 20, 1, 30, 0, 0, time.UTC)
			assert.Equal(
				t,
				time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC),
				weather.MetarStaleAt(overnight, issuedLate, staleAfterMin),
			)

			// METAR issued at 23:30Z stays at +90m (01:00Z < 02:00Z next day)
			issuedBeforeMidnight := time.Date(2026, 12, 19, 23, 30, 0, 0, time.UTC)
			assert.Equal(
				t,
				time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC),
				weather.MetarStaleAt(overnight, issuedBeforeMidnight, staleAfterMin),
			)
		},
	)

	t.Run("solar schedule points BCMT, SR, SS, and ECET are all parsed", func(t *testing.T) {
		t.Parallel()
		// Winter solstice at synthetic LZA1 (47.5000, 15.0000): BCMT ~06:06Z, SR ~06:43Z, SS ~15:11Z, ECET ~15:47Z
		date := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)

		bcmtToSS := weather.Station{
			ICAO: "LZA6",
			Lat:  47.5000,
			Lon:  15.0000,
			Hours: weather.StationHours{
				Metar: &weather.MetarHours{WinterUTC: "BCMT-SS"},
			},
		}
		availBefore := weather.EvaluateStationHours(bcmtToSS, date)
		assert.False(t, availBefore.IsOpen)
		assert.True(t, availBefore.NotYetAvailable)
		require.NotNil(t, availBefore.ExpectedAt)
		require.NotNil(t, availBefore.ClosesAt)
		assert.Equal(t, 6, availBefore.ExpectedAt.Hour())
		assert.Equal(t, 15, availBefore.ClosesAt.Hour())

		srToECET := weather.Station{
			ICAO: "LZA7",
			Lat:  47.5000,
			Lon:  15.0000,
			Hours: weather.StationHours{
				Metar: &weather.MetarHours{WinterUTC: "SR-ECET"},
			},
		}
		availBeforeSR := weather.EvaluateStationHours(srToECET, time.Date(2026, 12, 21, 6, 20, 0, 0, time.UTC))
		assert.False(t, availBeforeSR.IsOpen)
		assert.True(t, availBeforeSR.NotYetAvailable)
		require.NotNil(t, availBeforeSR.ExpectedAt)
		assert.True(t, availBeforeSR.ExpectedAt.After(time.Date(2026, 12, 21, 6, 30, 0, 0, time.UTC)))

		// Stale cap at SS when issued near sunset
		issuedNearSS := time.Date(2026, 12, 21, 14, 30, 0, 0, time.UTC)
		staleAtSS := weather.MetarStaleAt(bcmtToSS, issuedNearSS, staleAfterMin)
		assert.Equal(t, *availBefore.ClosesAt, staleAtSS)
	})
}

func TestSelectStations_UnknownPinsFallBackToTheAutomaticChoice(t *testing.T) {
	t.Parallel()

	ad := weather.AerodromeRef{ICAO: "LZA1", Lat: 47.5, Lon: 14.5, OwnMetar: true}
	stations := []weather.Station{{ICAO: "LZA1", Lat: 47.5, Lon: 14.5, Reports: []string{"metar"}}}
	pins := []weather.StationPin{{AerodromeICAO: "LZA1", StationICAO: "LZX7", Role: "reference"}}

	selected := weather.SelectStations(ad, pins, stations, 25, 1500)
	require.Len(t, selected, 1)
	assert.Equal(t, "LZA1", selected[0].Station.ICAO)
}
