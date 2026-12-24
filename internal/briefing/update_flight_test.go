package briefing_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
)

func TestService_UpdateFlight_NoAutomaticTitle(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	registrationID, routeID := env.aircraft(t), uuid.Must(uuid.NewV7())
	flightID := env.flight(t, "LZZ1", &registrationID)
	env.exec(t, `INSERT INTO app.route (id, user_id, name, source_format, source_file, source_sha256)
		VALUES ($1, $2, 'test', 'gpx', '', '')`, routeID, env.userID)
	env.exec(t, `UPDATE app.flight SET target_aerodrome = NULL, route_id = $1 WHERE id = $2`, routeID, flightID)

	named, err := env.service.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{Title: new("Named")})
	require.NoError(t, err)
	assert.Equal(t, "Named", *named.Flight.Title)

	cleared, err := env.service.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{Title: new("")})
	require.NoError(t, err)
	assert.Nil(t, cleared.Flight.Title)
}
