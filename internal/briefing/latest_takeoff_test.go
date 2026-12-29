package briefing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
)

// The routes fly between aerodromes at the same place, with ECET at 1611Z (see atClock), 1 h to the destination and
// 1 h 20 min to the alternate.
func TestEvaluate_RouteLatestTakeoffGolden(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		etd       time.Time
		alternate string
		want      string
	}{
		"bound by the destination":     {atClock(10, 0), noAlternate, "2026-12-26T15:11:00Z"},
		"bound by a longer alternate":  {atClock(10, 0), windGreen, "2026-12-26T14:51:00Z"},
		"alternate is the destination": {atClock(10, 0), sameAsDest, "2026-12-26T15:11:00Z"},
		"already missed":               {atClock(15, 45), noAlternate, "2026-12-26T15:11:00Z"},
		"arrival after midnight UTC":   {atClock(23, 30), noAlternate, "2026-12-26T15:11:00Z"},
		"alternate without arrival":    {atClock(10, 0), noTime, ""},
		"alternate without seed data":  {atClock(10, 0), noData, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := atETD(routeInput(t, windGreen, windGreen, tc.alternate), tc.etd)
			in.Aerodromes[1].TargetTime = tc.etd.Add(time.Hour)
			if tc.alternate == windGreen {
				in.Aerodromes[2].TargetTime = tc.etd.Add(80 * time.Minute)
			}

			finding, _ := departureDaylight(t, in)

			if tc.want == "" {
				assert.NotContains(t, finding.Reason, "latest takeoff", name)
				assert.NotContains(t, finding.Values, "latest_takeoff_utc", name)
				return
			}
			latest, err := time.Parse(time.RFC3339, tc.want)
			require.NoError(t, err)
			assert.Contains(t, finding.Reason, "; latest takeoff "+latest.Format("1504Z"), name)
			assert.Equal(t, tc.want, finding.Values["latest_takeoff_utc"], name)
		})
	}
}

func TestEvaluate_LatestTakeoffIsOmitted(t *testing.T) {
	t.Parallel()

	for name, in := range map[string]func() briefing.EvalInput{
		"no flight of that length fits into the day": func() briefing.EvalInput {
			in := routeInput(t, windGreen, windGreen, noAlternate)
			in.Aerodromes[1].TargetTime = in.ETD.Add(11 * time.Hour)
			return in
		},
		"destination without arrival time": func() briefing.EvalInput {
			return routeInput(t, windGreen, noTime, noAlternate)
		},
		"quick check": func() briefing.EvalInput {
			in := routeInput(t, windGreen, windGreen, noAlternate)
			in.FlightKind = briefing.FlightKindQuickCheck
			in.Aerodromes = in.Aerodromes[:1]
			in.Aerodromes[0].Role = briefing.RoleQuickCheck
			return in
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			finding, _ := departureDaylight(t, in())

			assert.NotContains(t, finding.Reason, "latest takeoff", name)
			assert.NotContains(t, finding.Values, "latest_takeoff_utc", name)
		})
	}
}

func TestEvaluate_LatestTakeoffBeforeTheDepartureSaysSo(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		etd  time.Time
		want string
	}{
		"departure in time":          {atClock(10, 0), "; latest takeoff 1511Z"},
		"departure just in time":     {atClock(15, 11), "; latest takeoff 1511Z"},
		"departure too late":         {atClock(15, 12), "; latest takeoff 1511Z, before the departure time"},
		"departure long after night": {atClock(23, 30), "; latest takeoff 1511Z, before the departure time"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := atETD(routeInput(t, windGreen, windGreen, noAlternate), tc.etd)
			in.Aerodromes[1].TargetTime = tc.etd.Add(time.Hour)

			finding, _ := departureDaylight(t, in)

			assert.True(t, strings.HasSuffix(finding.Reason, tc.want), finding.Reason)
		})
	}
}
