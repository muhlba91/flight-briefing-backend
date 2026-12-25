package briefing_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
)

func TestService_UpdateFlight_RouteTitle(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	registrationID, routeID := env.aircraft(t), uuid.Must(uuid.NewV7())
	flightID := env.flight(t, "LZZ1", &registrationID)
	env.exec(t, `INSERT INTO app.route (id, user_id, name, source_format, source_file, source_sha256)
		VALUES ($1, $2, 'test', 'gpx', '', '')`, routeID, env.userID)
	env.exec(t, `INSERT INTO app.route_waypoint (id, route_id, seq, lat, lon, altitude_ft, altitude_ref, kind)
		VALUES (uuidv7(), $1, 0, 46.5, 10.5, NULL, NULL, 'user'), (uuidv7(), $1, 1, 46.8, 11.2, 4500, 'amsl', 'user')`, routeID)
	env.exec(t, `UPDATE app.flight SET target_aerodrome = NULL, route_id = $1 WHERE id = $2`, routeID, flightID)

	named, err := env.service.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{Title: new("Named")})
	require.NoError(t, err)
	assert.Equal(t, "Named", *named.Flight.Title)

	cleared, err := env.service.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{Title: new("")})
	require.NoError(t, err)
	assert.Equal(t, "test", *cleared.Flight.Title, "a route has an automatic name")

	// its times would be wrong
	env.exec(t, `UPDATE app.route_waypoint SET altitude_ft = NULL, altitude_ref = NULL`)
	_, err = env.service.GetFlight(ctx, env.userID, flightID)
	require.ErrorContains(t, err, "has no level for point 1")
}
