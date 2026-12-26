package briefing_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
)

func (e *jobEnv) delay(t *testing.T, w testWorker, flightID uuid.UUID) briefing.FlightDetail {
	t.Helper()

	detail, err := w.UpdateFlight(context.Background(), e.userID, flightID, briefing.UpdateFlightParams{
		ETDUTC: new(e.clock.Now().Add(2 * time.Hour)),
	})
	require.NoError(t, err)
	return detail
}

func (e *jobEnv) refreshFailed(t *testing.T, flightID uuid.UUID) bool {
	t.Helper()

	status, err := e.service.GetBriefingStatus(context.Background(), e.userID, flightID)
	require.NoError(t, err)
	listed, _, err := e.service.ListFlights(context.Background(), e.userID, nil)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, status.RefreshFailed, listed[0].RefreshFailed)
	return status.RefreshFailed
}

func TestJobWorker_UpdateFlightForgetsEarlierFailures(t *testing.T) {
	ctx := context.Background()

	for name, expired := range map[string]bool{"a failed refresh": false, "an overdue run which the change ends": true} {
		t.Run(name, func(t *testing.T) {
			env := newJobEnv(t)
			first := env.start(t, idleConfig())
			flightID := env.flight(t, "LZZ1", nil)
			env.awaitState(t, env.enqueue(t, first, flightID).ID, briefing.JobStateSucceeded)
			first.stop()
			idle := env.worker(idleConfig())
			before := env.enqueue(t, idle, flightID)
			if expired {
				env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, before.ID)
			} else {
				env.exec(t, `UPDATE app.briefing_job SET state = 'failed', error_code = 'internal_error',
					finished_at = clock_timestamp(), retain_until = clock_timestamp() WHERE id = $1`, before.ID)
				require.True(t, env.refreshFailed(t, flightID))
			}

			changed := env.delay(t, idle, flightID)
			assert.False(t, env.refreshFailed(t, flightID))
			if expired {
				assert.Equal(t, briefing.JobStateExpired, env.job(t, before.ID).State)
				assert.InDelta(t, 1, idle.metric(t, "briefing_job_outcomes_total",
					map[string]string{"outcome": briefing.JobStateExpired}), 0)
			}

			require.NoError(t, idle.CancelJob(ctx, env.userID, flightID, changed.Flight.Job.ID))
			assert.False(t, env.refreshFailed(t, flightID))

			env.exec(t, `UPDATE app.briefing_job SET retain_until = clock_timestamp() WHERE state <> 'queued'`)
			cfg := idleConfig()
			cfg.SweepInterval = 10 * time.Millisecond
			worker := env.start(t, cfg)
			// the run from before the change must not become the newest one again
			eventually(t, func(t testingT) bool {
				return env.count(t, `SELECT count(*) FROM app.briefing_job WHERE flight_id = $1`, flightID) == 0
			})
			env.awaitState(t, env.enqueue(t, worker, flightID).ID, briefing.JobStateSucceeded)
			assert.False(t, env.refreshFailed(t, flightID))
		})
	}
}

// the final transaction of the run holds the flight lock, so the change waits for it and hides its snapshot.
func TestJobWorker_UpdateFlightAsARunEnds(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	job := env.enqueue(t, worker, flightID)
	await(t, held.entered)

	blocker, err := env.owner.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(ctx) }()
	_, err = blocker.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, db.SeedAdvisoryLockKey)
	require.NoError(t, err)
	waiting := func(n int64) {
		eventually(t, func(t testingT) bool {
			return env.count(t, `SELECT count(*) FROM pg_locks WHERE NOT granted`) >= n
		})
	}
	close(held.open)
	waiting(1)
	var changed briefing.FlightDetail
	done := make(chan error, 1)
	go func() {
		var updateErr error
		changed, updateErr = worker.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{
			ETDUTC: new(env.clock.Now().Add(2 * time.Hour)),
		})
		done <- updateErr
	}()
	waiting(2)
	require.NoError(t, blocker.Rollback(ctx))
	require.NoError(t, <-done)

	assert.Equal(t, briefing.JobStateSucceeded, env.job(t, job.ID).State)
	assert.Nil(t, changed.LatestSnapshot)
	assert.Equal(t, int64(1), env.count(t, `SELECT version_floor FROM app.flight WHERE id = $1`, flightID))
	env.awaitState(t, changed.Flight.Job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, int64(2), env.snapshots(t, flightID))
}

func TestJobWorker_UpdateFlightDuringARun(t *testing.T) {
	for name, local := range map[string]bool{"on the worker of the run": true, "on another one": false} {
		t.Run(name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			worker := env.start(t, idleConfig())
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)
			editor := worker
			if !local {
				editor = env.worker(idleConfig())
			}

			changed := env.delay(t, editor, flightID)

			if local {
				await(t, held.stopped)
				assert.InDelta(t, 1, editor.metric(t, "briefing_job_outcomes_total",
					map[string]string{"outcome": briefing.JobStateCanceled}), 0)
			} else {
				// the run goes on and ends after the change
				close(held.open)
			}
			worker.awaitDiscarded(t)
			assert.Equal(t, briefing.JobStateCanceled, env.job(t, job.ID).State)
			env.awaitState(t, changed.Flight.Job.ID, briefing.JobStateSucceeded)
			assert.Equal(t, int64(1), env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_UpdateFlightRouteTitle(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	registrationID, routeID := env.aircraft(t), uuid.Must(uuid.NewV7())
	flightID := env.flight(t, "LZZ1", &registrationID)
	env.exec(t, `INSERT INTO app.route (id, user_id, name, source_format, source_file, source_sha256)
		VALUES ($1, $2, 'test', 'gpx', '', '')`, routeID, env.userID)
	env.exec(t, `INSERT INTO app.route_waypoint (id, route_id, seq, lat, lon, altitude_ft, altitude_ref, kind)
		VALUES (uuidv7(), $1, 0, 46.5, 10.5, NULL, NULL, 'user'), (uuidv7(), $1, 1, 46.8, 11.2, 4500, 'amsl', 'user')`, routeID)
	env.exec(t, `UPDATE app.flight SET target_aerodrome = NULL, route_id = $1 WHERE id = $2`, routeID, flightID)

	editor := env.worker(idleConfig())
	named, err := editor.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{Title: new("Named")})
	require.NoError(t, err)
	assert.Equal(t, "Named", *named.Flight.Title)

	cleared, err := editor.UpdateFlight(ctx, env.userID, flightID, briefing.UpdateFlightParams{Title: new("")})
	require.NoError(t, err)
	assert.Equal(t, "test", *cleared.Flight.Title, "a route has an automatic name")

	// its times would be wrong
	env.exec(t, `UPDATE app.route_waypoint SET altitude_ft = NULL, altitude_ref = NULL`)
	_, err = env.service.GetFlight(ctx, env.userID, flightID)
	require.ErrorContains(t, err, "has no level for point 1")
}

func TestJobWorker_UpdateFlightStopsAnOverdueRun(t *testing.T) {
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	before := env.enqueue(t, worker, flightID)
	await(t, held.entered)
	env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, before.ID)

	env.delay(t, worker, flightID)

	await(t, held.stopped)
	assert.Equal(t, briefing.JobStateExpired, env.job(t, before.ID).State)
}
