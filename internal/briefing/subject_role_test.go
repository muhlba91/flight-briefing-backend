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
