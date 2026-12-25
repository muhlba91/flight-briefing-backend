package briefing_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

func TestCruiseSpeed(t *testing.T) {
	point := func(altitude float64, tas any) map[string]any {
		return map[string]any{"pressure_alt_ft": altitude, "tas_kt": tas}
	}
	aircraft := &briefing.AircraftInput{
		CruiseDefault: profiles.AircraftTypeCruiseDefault{TASKt: 90},
		CruiseProfiles: &profiles.AircraftTypeCruiseProfiles{Profiles: map[string]profiles.AircraftCruiseProfile{
			"65_performance": {Points: []map[string]any{
				point(8000, 130.0), point(2000, 100.0), point(4000, 110.0), point(10000, nil),
				point(4000, 112.0),
			}},
			"60%":        {Points: []map[string]any{point(2000, 95.0)}},
			"MCP":        {Points: []map[string]any{point(2000, 9.0), point(3000, 118.0)}},
			"55%":        {Points: []map[string]any{point(2000, nil)}},
			"75_economy": {Points: []map[string]any{point(2000, 120.0)}},
			"75 economy": {Points: []map[string]any{point(2000, 125.0)}},
		}},
	}

	for name, tc := range map[string]struct {
		setting  string
		altitude int
		tas      float64
		source   string
		outside  bool
	}{
		"between two points":        {"65 % - Performance", 3000, 105, briefing.TASSourceProfile, false},
		"the lower of two speeds":   {"65 % - Performance", 4000, 110, briefing.TASSourceProfile, false},
		"at the lowest point":       {"65 % - Performance", 2000, 100, briefing.TASSourceProfile, false},
		"at the highest point":      {"65 % - PERFORMANCE", 8000, 130, briefing.TASSourceProfile, false},
		"below the table":           {"65 % - Performance", 1000, 100, briefing.TASSourceClamped, false},
		"above the table":           {"65 % - Performance", 9000, 130, briefing.TASSourceClamped, true},
		"at a point without speed":  {"65 % - Performance", 10000, 130, briefing.TASSourceClamped, true},
		"power as the key":          {"60 %", 2000, 95, briefing.TASSourceProfile, false},
		"name as the key":           {"MCP", 3000, 118, briefing.TASSourceProfile, false},
		"unusable lowest speed":     {"MCP", 2000, 118, briefing.TASSourceClamped, false},
		"table without any speed":   {"55 %", 2000, 90, briefing.TASSourceDefault, false},
		"unknown setting":           {"45 %", 2000, 90, briefing.TASSourceDefault, false},
		"no setting":                {"", 2000, 90, briefing.TASSourceDefault, false},
		"power without the mixture": {"65 %", 2000, 90, briefing.TASSourceDefault, false},
		"two matching profiles":     {"75 % - Economy", 2000, 90, briefing.TASSourceDefault, false},
	} {
		t.Run(name, func(t *testing.T) {
			tas, source, outside := briefing.CruiseSpeedForTest(aircraft, tc.setting, tc.altitude)

			assert.InDelta(t, tc.tas, tas, 1e-9)
			assert.Equal(t, tc.source, source)
			assert.Equal(t, tc.outside, outside)
		})
	}
}
