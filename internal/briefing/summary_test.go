package briefing_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// briefed runs a first briefing of a quick check and returns the flight as the list and the detail show it.
func (e *jobEnv) briefed(t *testing.T, flightID uuid.UUID) (briefing.FlightSummary, briefing.FlightDetail) {
	t.Helper()

	e.run(t, e.start(t, idleConfig()), flightID, briefing.TriggerCreate, briefing.JobStateSucceeded)
	return e.shown(t, flightID)
}

func (e *jobEnv) shown(t *testing.T, flightID uuid.UUID) (briefing.FlightSummary, briefing.FlightDetail) {
	t.Helper()

	detail, err := e.service.GetFlight(context.Background(), e.userID, flightID)
	require.NoError(t, err)
	listed, _, err := e.service.ListFlights(context.Background(), e.userID, nil)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.NotNil(t, detail.LatestSnapshot)
	return listed[0], detail
}

func TestService_FlightCarriesTheEndOfItsEarliestCheck(t *testing.T) {
	env := newJobEnv(t)
	env.fetcher.raw = map[string]string{"taf:LZZ1": "TAF LZZ1 260800Z 2609/2618 27007KT 6000 SCT045"}

	listed, detail := env.briefed(t, env.flight(t, "LZZ1", nil))

	require.NotNil(t, listed.Overall)
	assert.Equal(t, briefing.RatingAmber, listed.Overall.Rating)
	// the METAR of 09:00 is 90 min old at 10:30, before the next TAF is due
	end := utcTime(2026, time.December, 26, 10, 30)
	require.NotNil(t, listed.EarliestStaleAt)
	assert.Equal(t, end, listed.EarliestStaleAt.UTC())
	require.NotNil(t, detail.Flight.EarliestStaleAt)
	assert.Equal(t, end, detail.Flight.EarliestStaleAt.UTC())
}

func TestService_TotalOutageLeavesNoEnd(t *testing.T) {
	env := newJobEnv(t)
	env.fetcher.down = weather.ErrUpstreamUnreachable

	listed, detail := env.briefed(t, env.flight(t, "LZZ1", nil))

	assert.Nil(t, listed.EarliestStaleAt)
	assert.Nil(t, detail.Flight.EarliestStaleAt)
}

// the departure is 1 h after the evaluation, so a departure moved 10 h later was not checked in time.
func TestService_CheckedInTimeFollowsTheDeparture(t *testing.T) {
	env := newJobEnv(t)
	flightID := env.flight(t, "LZZ1", nil)
	requireChecked := func(want bool, listed briefing.FlightSummary, detail briefing.FlightDetail) {
		t.Helper()
		assert.Equal(t, want, listed.CheckedInTime)
		assert.Equal(t, want, detail.Flight.CheckedInTime)
		assert.Equal(t, want, detail.LatestSnapshot.CheckedInTime)
	}

	listed, detail := env.briefed(t, flightID)
	requireChecked(true, listed, detail)

	env.exec(t, `UPDATE app.flight SET etd_utc = etd_utc + interval '10 hours' WHERE id = $1`, flightID)
	listed, detail = env.shown(t, flightID)
	requireChecked(false, listed, detail)
}
