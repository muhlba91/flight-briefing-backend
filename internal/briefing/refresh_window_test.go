package briefing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

func evaluateWithWindow(t *testing.T, window time.Duration, now, etd time.Time, metar string) briefing.EvalResult {
	t.Helper()
	const taf = "TAF LZA1 260500Z 2606/2706 31006KT CAVOK"
	in := quickCheckAt(t, now, etd, ownReport(t, now, metar, taf))
	in.RefreshWindow = window
	res, err := evaluateChecked(t, in)
	require.NoError(t, err)
	return res
}

func TestEvaluate_RefreshWindow(t *testing.T) {
	t.Parallel()

	now := atClock(9, 15)

	t.Run("a METAR is required within a longer window", func(t *testing.T) {
		t.Parallel()
		etd := now.Add(135 * time.Minute)
		for _, tc := range []struct {
			window time.Duration
			rating string
		}{{0, briefing.RatingGreen}, {150 * time.Minute, briefing.RatingPurple}} {
			res := evaluateWithWindow(t, tc.window, now, etd, "")
			assert.Equal(t, tc.rating, *findCheck(t, res.Findings, "LZA1", rules.CheckCeiling).Rating, tc.window)
		}
	})

	t.Run("none is required before a shorter one, which ends the green", func(t *testing.T) {
		t.Parallel()
		etd := now.Add(90 * time.Minute)
		res := evaluateWithWindow(t, time.Hour, now, etd, "")
		ceiling := findCheck(t, res.Findings, "LZA1", rules.CheckCeiling)
		assert.Equal(t, briefing.RatingGreen, *ceiling.Rating)
		require.NotNil(t, ceiling.StaleAt)
		assert.Equal(t, etd.Add(-time.Hour), *ceiling.StaleAt)
	})
}

func TestJobWorker_RefreshWindow(t *testing.T) {
	env := newJobEnv(t)
	env.service = env.service.WithRefreshWindow(30 * time.Minute)
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)

	env.run(t, worker, flightID, briefing.TriggerCreate, briefing.JobStateSucceeded)

	// the flight departs 1 h from now
	end := env.clock.Now().Add(30 * time.Minute)
	var ends []time.Time
	for _, f := range env.latest(t, flightID).Findings {
		if f.StaleAt != nil {
			ends = append(ends, f.StaleAt.UTC())
		}
	}
	assert.Contains(t, ends, end)
}
