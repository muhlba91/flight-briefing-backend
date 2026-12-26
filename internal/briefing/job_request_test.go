package briefing_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
)

func requestConfig() briefing.JobConfig {
	cfg := idleConfig()
	cfg.RefreshCooldown = time.Minute
	return cfg
}

func quickCheck(env *jobEnv) briefing.CreateQuickCheckParams {
	return briefing.CreateQuickCheckParams{TargetAerodrome: "LZZ1", ETDUTC: env.clock.Now().Add(time.Hour)}
}

func requireRetry(t *testing.T, err, reason error) time.Duration {
	t.Helper()

	require.ErrorIs(t, err, reason)
	var retry *briefing.RetryLaterError
	require.ErrorAs(t, err, &retry)
	return retry.After
}

func TestJobWorker_RefreshFlight(t *testing.T) {
	ctx := context.Background()

	t.Run("two at once queue one job", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(requestConfig())
		flightID := env.flight(t, "LZZ1", nil)

		var group sync.WaitGroup
		var details [2]briefing.FlightDetail
		var existing [2]bool
		var errs [2]error
		for i := range details {
			group.Go(func() {
				details[i], existing[i], errs[i] = idle.RefreshFlight(ctx, env.userID, flightID)
			})
		}
		group.Wait()

		require.NoError(t, errors.Join(errs[:]...))
		assert.Equal(t, details[0].Flight.Job.ID, details[1].Flight.Job.ID)
		assert.NotEqual(t, existing[0], existing[1])
		assert.Equal(t, int64(1),
			env.count(t, `SELECT count(*) FROM app.briefing_job WHERE flight_id = $1`, flightID))
		assert.Equal(t, int64(1), env.sequence(t, flightID))
	})

	t.Run("during the first run returns that job despite a full queue", func(t *testing.T) {
		env := newJobEnv(t)
		cfg := requestConfig()
		cfg.MaxQueuedPerUser = 1
		idle := env.worker(cfg)
		created, err := idle.CreateQuickCheck(ctx, env.userID, quickCheck(env))
		require.NoError(t, err)
		assert.False(t, created.Flight.Refreshing)
		assert.Nil(t, created.LatestSnapshot)

		detail, existing, err := idle.RefreshFlight(ctx, env.userID, created.Flight.ID)

		require.NoError(t, err)
		assert.True(t, existing)
		assert.Equal(t, created.Flight.Job.ID, detail.Flight.Job.ID)
		assert.Equal(t, briefing.TriggerCreate, detail.Flight.Job.Trigger)
		assert.False(t, detail.Flight.Refreshing, "a flight without a snapshot is not refreshing")
	})

	t.Run("cooldown runs and ends", func(t *testing.T) {
		env := newJobEnv(t)
		worker := env.start(t, requestConfig())
		created, err := worker.CreateQuickCheck(ctx, env.userID, quickCheck(env))
		require.NoError(t, err)
		env.awaitState(t, created.Flight.Job.ID, briefing.JobStateSucceeded)

		_, _, err = worker.RefreshFlight(ctx, env.userID, created.Flight.ID)
		after := requireRetry(t, err, briefing.ErrRefreshCooldown)
		assert.Greater(t, after, 50*time.Second)
		assert.LessOrEqual(t, after, time.Minute)

		env.exec(t, `UPDATE app.briefing_job SET finished_at = clock_timestamp() - interval '2 minutes'`)
		worker.stop()
		detail, existing, err := env.worker(requestConfig()).RefreshFlight(ctx, env.userID, created.Flight.ID)
		require.NoError(t, err)
		assert.False(t, existing)
		assert.True(t, detail.Flight.Refreshing)
		assert.NotNil(t, detail.LatestSnapshot)
	})

	ended := map[string]string{
		briefing.JobStateCanceled: `UPDATE app.briefing_job SET state = 'canceled', cancel_reason = 'user',
			finished_at = clock_timestamp(), retain_until = clock_timestamp() + interval '1 hour' WHERE id = $1`,
		briefing.JobStateFailed: `UPDATE app.briefing_job SET state = 'failed', error_code = 'internal_error',
			finished_at = clock_timestamp(), retain_until = clock_timestamp() + interval '1 hour' WHERE id = $1`,
		briefing.JobStateExpired: `UPDATE app.briefing_job SET state = 'expired',
			finished_at = clock_timestamp(), retain_until = clock_timestamp() + interval '1 hour' WHERE id = $1`,
	}
	for state, end := range ended {
		t.Run("no cooldown after a "+state+" run following a successful one", func(t *testing.T) {
			env := newJobEnv(t)
			worker := env.start(t, requestConfig())
			created, err := worker.CreateQuickCheck(ctx, env.userID, quickCheck(env))
			require.NoError(t, err)
			env.awaitState(t, created.Flight.Job.ID, briefing.JobStateSucceeded)
			worker.stop()
			idle := env.worker(requestConfig())
			flightID := created.Flight.ID
			// past the cooldown of the successful run, so that a second job can be queued
			env.exec(t, `UPDATE app.briefing_job SET finished_at = clock_timestamp() - interval '2 minutes'`)
			detail, _, err := idle.RefreshFlight(ctx, env.userID, flightID)
			require.NoError(t, err)
			env.exec(t, end, detail.Flight.Job.ID)
			// the successful run ended just now again, only the newest job decides
			env.exec(t, `UPDATE app.briefing_job SET finished_at = clock_timestamp() WHERE state = 'succeeded'`)

			next, existing, err := idle.RefreshFlight(ctx, env.userID, flightID)

			require.NoError(t, err)
			assert.False(t, existing)
			assert.NotEqual(t, detail.Flight.Job.ID, next.Flight.Job.ID)
		})
	}

	t.Run("an active job wins over a full queue", func(t *testing.T) {
		env := newJobEnv(t)
		cfg := requestConfig()
		cfg.MaxQueued = 1
		idle := env.worker(cfg)
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, idle, flightID)

		detail, existing, err := idle.RefreshFlight(ctx, env.userID, flightID)

		require.NoError(t, err)
		assert.True(t, existing)
		assert.Equal(t, job.ID, detail.Flight.Job.ID)
	})

	t.Run("an overdue job is replaced at once", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(requestConfig())
		flightID := env.flight(t, "LZZ1", nil)
		detail, _, err := idle.RefreshFlight(ctx, env.userID, flightID)
		require.NoError(t, err)
		env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, detail.Flight.Job.ID)

		next, existing, err := idle.RefreshFlight(ctx, env.userID, flightID)

		require.NoError(t, err)
		assert.False(t, existing)
		assert.NotEqual(t, detail.Flight.Job.ID, next.Flight.Job.ID)
		assert.Equal(t, briefing.JobStateExpired, env.job(t, detail.Flight.Job.ID).State)
	})

	t.Run("a cancel which commits first leads to a new job", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(requestConfig())
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, idle, flightID)

		var detail briefing.FlightDetail
		var existing bool
		var refreshErr error
		var group sync.WaitGroup
		err := db.WithTx(ctx, env.app, func(txCtx context.Context, tx pgx.Tx) error {
			_, cancelErr := sqlc.New(tx).CancelBriefingJob(txCtx, sqlc.CancelBriefingJobParams{
				RetentionSeconds: 60, ID: &job.ID, FlightID: flightID, UserID: env.userID, CancelReason: "user",
			})
			group.Go(func() { detail, existing, refreshErr = idle.RefreshFlight(ctx, env.userID, flightID) })
			eventually(t, func(t testingT) bool {
				return env.count(t, `SELECT count(*) FROM pg_locks WHERE NOT granted`) > 0
			}, "the refresh waits for the cancel")
			return cancelErr
		})
		group.Wait()

		require.NoError(t, errors.Join(err, refreshErr))
		assert.False(t, existing)
		assert.NotEqual(t, job.ID, detail.Flight.Job.ID)
		assert.Equal(t, briefing.JobStateQueued, detail.Flight.Job.State)
	})

	t.Run("a foreign flight is not found", func(t *testing.T) {
		env := newJobEnv(t)
		_, _, err := env.worker(requestConfig()).
			RefreshFlight(ctx, uuid.Must(uuid.NewV7()), env.flight(t, "LZZ1", nil))
		require.ErrorIs(t, err, briefing.ErrFlightNotFound)
	})
}

func TestJobWorker_WithoutDatabase(t *testing.T) {
	ctx := context.Background()
	worker := briefing.NewJobWorker(briefing.NewService(nil, nil, nil, nil, "test", nil), requestConfig(), nil)
	id := uuid.Must(uuid.NewV7())

	_, _, err := worker.RefreshFlight(ctx, id, id)
	require.ErrorIs(t, err, briefing.ErrNilPool)
	require.ErrorIs(t, worker.CancelJob(ctx, id, id, id), briefing.ErrNilPool)
}

func TestJobWorker_RefreshFailedUntilTheNextSuccess(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	idle := env.worker(requestConfig())
	created, err := idle.CreateQuickCheck(ctx, env.userID, quickCheck(env))
	require.NoError(t, err)
	flightID := created.Flight.ID

	requireFailed := func(want bool, step string) {
		t.Helper()
		status, statusErr := env.service.GetBriefingStatus(ctx, env.userID, flightID)
		require.NoError(t, statusErr)
		detail, detailErr := env.service.GetFlight(ctx, env.userID, flightID)
		require.NoError(t, detailErr)
		list, _, listErr := env.service.ListFlights(ctx, env.userID, nil)
		require.NoError(t, listErr)
		require.Len(t, list, 1)
		assert.Equal(t, want, status.RefreshFailed, "status: "+step)
		assert.Equal(t, want, detail.Flight.RefreshFailed, "detail: "+step)
		assert.Equal(t, want, list[0].RefreshFailed, "list: "+step)

		assert.Positive(t, status.Sequence, step)
		assert.Equal(t, status.Sequence, detail.Flight.Sequence, "detail: "+step)
		assert.Equal(t, status.Sequence, list[0].Sequence, "list: "+step)
	}
	refresh := func() uuid.UUID {
		t.Helper()
		env.exec(t, `UPDATE app.briefing_job SET finished_at = clock_timestamp() - interval '2 minutes'
			WHERE state = 'succeeded'`)
		detail, _, refreshErr := idle.RefreshFlight(ctx, env.userID, flightID)
		require.NoError(t, refreshErr)
		return detail.Flight.Job.ID
	}
	end := func(id uuid.UUID, set string) {
		t.Helper()
		env.exec(t, `UPDATE app.briefing_job SET `+set+`, finished_at = clock_timestamp(),
			retain_until = clock_timestamp() + interval '1 hour' WHERE id = $1`, id)
	}

	end(created.Flight.Job.ID, `state = 'failed', error_code = 'internal_error'`)
	requireFailed(false, "failed without a snapshot")

	worker := env.start(t, requestConfig())
	env.awaitState(t, refresh(), briefing.JobStateSucceeded)
	worker.stop()
	requireFailed(false, "succeeded")

	end(refresh(), `state = 'canceled', cancel_reason = 'user'`)
	requireFailed(false, "canceled after a success")

	end(refresh(), `state = 'expired'`)
	requireFailed(true, "expired")
	active := refresh()
	requireFailed(true, "a new run is queued")
	end(active, `state = 'canceled', cancel_reason = 'user'`)
	requireFailed(true, "the new run was canceled")

	env.start(t, requestConfig())
	env.awaitState(t, refresh(), briefing.JobStateSucceeded)
	requireFailed(false, "succeeded again")
}

func TestJobWorker_QueueLimits(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		perUser int
		total   int
	}{
		{name: "per user", perUser: 1, total: 50},
		{name: "of all users", perUser: 5, total: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newJobEnv(t)
			cfg := requestConfig()
			cfg.MaxQueuedPerUser, cfg.MaxQueued = tc.perUser, tc.total
			idle := env.worker(cfg)
			waiting := env.flight(t, "LZZ1", nil)
			env.enqueue(t, idle, env.flight(t, "LZZ1", nil))

			_, err := idle.CreateQuickCheck(ctx, env.userID, quickCheck(env))
			assert.Equal(t, briefing.QueueRetryAfter, requireRetry(t, err, briefing.ErrQueueFull))
			assert.Equal(t, int64(2), env.count(t, `SELECT count(*) FROM app.flight`), "no flight is left behind")

			_, _, err = idle.RefreshFlight(ctx, env.userID, waiting)
			requireRetry(t, err, briefing.ErrQueueFull)
			assert.Equal(t, int64(1), env.count(t, `SELECT count(*) FROM app.briefing_job`))

			env.exec(t, `UPDATE app.briefing_job SET state = 'running', claimed_by = 'other', attempt = 1,
				started_at = clock_timestamp(), lease_until = clock_timestamp() + interval '1 minute'`)
			_, _, err = idle.RefreshFlight(ctx, env.userID, waiting)
			require.NoError(t, err, "a running job does not count")
		})
	}
}

func TestJobWorker_Progress(t *testing.T) {
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()
	worker := env.start(t, requestConfig())
	job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
	await(t, held.entered)

	progress := env.awaitHeldTarget(t, job.ID)
	assert.Equal(t, briefing.JobStageFetching, progress.Stage)
	statuses := func(progress briefing.JobProgress) map[string]string {
		byStation := make(map[string]string, len(progress.Stations))
		for _, station := range progress.Stations {
			byStation[station.ICAO] = station.Status
		}
		return byStation
	}
	assert.Equal(t, briefing.StationStatusPending, statuses(progress)["LZZ1"])
	assert.Equal(t, briefing.StationStatusDone, statuses(progress)["LZZ8"], "the station issues only a METAR")

	close(held.open)
	env.awaitState(t, job.ID, briefing.JobStateSucceeded)
	progress = env.progress(t, job.ID)
	assert.Equal(t, briefing.JobStageEvaluating, progress.Stage)
	assert.Equal(t, briefing.StationStatusDone, statuses(progress)["LZZ1"])

	for _, tc := range []struct {
		name    string
		missing string
		empty   []string
		raw     map[string]string
		want    string
	}{
		{name: "METAR fails", missing: "metar:LZZ1", want: briefing.StationStatusPartial},
		{name: "TAF fails", missing: "taf:LZZ1", want: briefing.StationStatusPartial},
		{name: "no TAF now", empty: []string{"taf:LZZ1"}, want: briefing.StationStatusPartial},
		{name: "nothing now", empty: []string{"metar:LZZ1", "taf:LZZ1"}, want: briefing.StationStatusNoReport},
		{
			name: "METAR fails and no TAF now", missing: "metar:LZZ1", empty: []string{"taf:LZZ1"},
			want: briefing.StationStatusFailed,
		},
		{
			name: "METAR is NIL", raw: map[string]string{"metar:LZZ1": "METAR LZZ1 260900Z NIL"},
			want: briefing.StationStatusPartial,
		},
		{
			name: "METAR is NIL and TAF canceled", raw: map[string]string{
				"metar:LZZ1": "METAR LZZ1 260900Z NIL", "taf:LZZ1": "TAF LZZ1 260800Z 2609/2618 CNL",
			},
			want: briefing.StationStatusNoReport,
		},
	} {
		env.fetcher.missing, env.fetcher.empty, env.fetcher.raw = tc.missing, tc.empty, tc.raw
		next := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
		env.awaitState(t, next.ID, briefing.JobStateSucceeded)
		assert.Equal(t, tc.want, statuses(env.progress(t, next.ID))["LZZ1"], tc.name)
	}
}

func TestJobWorker_ProgressFailureDoesNotEndTheRun(t *testing.T) {
	env := newJobEnv(t)
	env.exec(t, `REVOKE UPDATE (progress) ON app.briefing_job FROM flight_briefing_app`)
	worker := env.start(t, requestConfig())
	flightID := env.flight(t, "LZZ1", nil)
	job := env.enqueue(t, worker, flightID)

	// the run still ends, only the requeue and sweep statements would need the column
	done := env.awaitState(t, job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, int32(1), done.Attempt)
	assert.Equal(t, int64(1), env.snapshots(t, flightID))
	assert.Contains(t, env.logs.String(), "failed to write briefing job progress")
}

func TestJobWorker_ReplacedOverdueRunStops(t *testing.T) {
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	overdue := env.enqueue(t, worker, flightID)
	await(t, held.entered)
	env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, overdue.ID)

	_, existing, err := worker.RefreshFlight(context.Background(), env.userID, flightID)
	require.NoError(t, err)
	require.False(t, existing)

	await(t, held.stopped)
	assert.InDelta(t, 1, worker.metric(t, "briefing_job_outcomes_total",
		map[string]string{"outcome": briefing.JobStateExpired}), 0)
}

func TestJobWorker_StoresAHazardWithoutACheck(t *testing.T) {
	env := newJobEnv(t)
	env.fetcher.raw = map[string]string{"metar:LZZ1": "METAR LZZ1 260900Z 09006KT 9999 SQ FEW045 04/M02 Q1022"}
	worker := env.start(t, requestConfig())
	job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
	done := env.awaitState(t, job.ID, briefing.JobStateSucceeded)

	var item string
	require.NoError(t, env.owner.QueryRow(context.Background(), `
		SELECT item FROM app.not_checked_item WHERE snapshot_id = $1 AND reason = 'not_rated'`,
		done.SnapshotID).Scan(&item))
	assert.Equal(t, "LZZ1 METAR: SQ", item)
}
