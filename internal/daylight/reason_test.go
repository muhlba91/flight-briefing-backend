package daylight_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/daylight"
)

func TestEvaluate_EveryReasonNamesItsAerodrome(t *testing.T) {
	t.Parallel()

	dep := daylight.Aerodrome{ICAO: "LZA1", Lat: 45.2, Lon: 12.4}
	arr := daylight.Aerodrome{ICAO: "LZA2", Lat: 45.2, Lon: 12.4}
	clock := func(hour, minute int) time.Time {
		return time.Date(2026, time.December, 26, hour, minute, 0, 0, time.UTC)
	}

	for name, tc := range map[string]struct {
		eta    time.Time
		rating string
		want   string
	}{
		"green landing":             {clock(12, 0), daylight.RatingGreen, "before sunset (1533Z) at LZA2"},
		"landing close to sunset":   {clock(15, 20), daylight.RatingAmber, "before sunset (1533Z) at LZA2"},
		"landing in civil twilight": {clock(15, 45), daylight.RatingAmber, "civil twilight at LZA2"},
		"landing after ECET":        {clock(16, 30), daylight.RatingRed, "after ECET (1607Z) at LZA2"},
		"no arrival time":           {time.Time{}, daylight.RatingUnknown, "Daylight unavailable at LZA2: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := daylight.Evaluate(daylight.EvalInput{
				FlightKind: daylight.FlightKindRoute, Dep: dep, Arr: &arr, ETD: clock(10, 0), ETA: &tc.eta,
				SunsetGreenMarginMin: 30, TimeDisplay: daylight.TimeDisplayUTC,
			})

			assert.Equal(t, tc.rating, res.Rating, name)
			assert.Contains(t, res.Reason, tc.want, name)
		})
	}

	quick := daylight.Evaluate(daylight.EvalInput{FlightKind: daylight.FlightKindQuickCheck, Dep: dep})
	assert.Contains(t, quick.Reason, "Daylight unavailable at LZA1: ")
}
