package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
)

func TestEvaluate_FindingsCarryTheRoleOfTheirAerodrome(t *testing.T) {
	t.Parallel()

	now := utcTime(2026, time.December, 26, 9, 0)
	for role, want := range map[string]string{
		briefing.RoleQuickCheck:  "quick_check",
		briefing.RoleDeparture:   "departure",
		briefing.RoleDestination: "destination",
		briefing.RoleAlternate:   "alternate",
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			res := evaluateRole(t, role, now, now.Add(time.Hour), ownReport(t, now,
				"METAR LZA1 260850Z 31006KT CAVOK 04/M02 Q1022", "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"))

			require.NotEmpty(t, res.Findings)
			for _, finding := range res.Findings {
				require.NotNil(t, finding.SubjectRole, finding.Reason)
				assert.Equal(t, want, *finding.SubjectRole)
			}
		})
	}
}

func TestRateFlight_FindingOutsideEveryAerodrome(t *testing.T) {
	t.Parallel()

	aerodromes := []briefing.AerodromeEvalInput{
		{Role: briefing.RoleDeparture},
		{Role: briefing.RoleDestination},
		{Role: briefing.RoleAlternate, SameAsDestination: true},
		{Role: "out_of_seed", OutOfSeed: true},
		{Role: "no_arrival_time", NoArrivalTime: true},
	}
	rating := briefing.RatingRed
	for name, role := range map[string]*string{
		"no role":            nil,
		"role of no part":    new(briefing.RoleQuickCheck),
		"role which skipped": new(briefing.RoleAlternate),
		"out of seed":        new("out_of_seed"),
		"no arrival time":    new("no_arrival_time"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := briefing.RateFlightForTest(aerodromes, []briefing.Finding{
				{Kind: briefing.KindCheck, Subject: "LZZ1", SubjectRole: role, Rating: &rating},
			})

			require.ErrorContains(t, err, "belongs to no rated part")
		})
	}
}
