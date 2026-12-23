package briefing_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	jobWait = 10 * time.Second
	jobPoll = 5 * time.Millisecond
)

type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// jobFetcher answers every station with calm weather. Its hook runs before each batch and can wait or fail.
type jobFetcher struct {
	mu     sync.Mutex
	hook   func(ctx context.Context) error
	calls  int
	bypass []bool
}

func (f *jobFetcher) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
	bypassCache bool,
) ([]weather.FetchResult, []error) {
	f.mu.Lock()
	f.calls++
	f.bypass = append(f.bypass, bypassCache)
	hook := f.hook
	f.mu.Unlock()

	results := make([]weather.FetchResult, len(reqs))
	errs := make([]error, len(reqs))
	var hookErr error
	if hook != nil {
		hookErr = hook(ctx)
	}
	for i, req := range reqs {
		if hookErr != nil {
			errs[i] = hookErr
			continue
		}
		raw := fmt.Sprintf("METAR %s 260900Z 27006KT 9999 FEW045 04/M02 Q1022", req.StationICAO)
		if req.Kind == weather.FetchKindTaf {
			raw = fmt.Sprintf("TAF %s 260800Z 2609/2618 27007KT 9999 SCT045", req.StationICAO)
		}
		results[i] = weather.FetchResult{
			StationICAO: req.StationICAO,
			Kind:        req.Kind,
			Status:      weather.FetchStatusOK,
			RawText:     raw,
			FetchedAt:   utcTime(2026, time.December, 26, 9, 15),
		}
	}
	return results, errs
}

func (f *jobFetcher) setHook(hook func(ctx context.Context) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hook = hook
}

// gate holds the first fetch until it is opened or the context of the run ends.
type gate struct {
	entered chan struct{}
	open    chan struct{}
	stopped chan struct{}
}

func (f *jobFetcher) holdFirst() gate {
	g := gate{entered: make(chan struct{}), open: make(chan struct{}), stopped: make(chan struct{})}
	var once sync.Once
	f.setHook(func(ctx context.Context) error {
		first := false
		once.Do(func() { first = true })
		if !first {
			return nil
		}
		close(g.entered)
		select {
		case <-g.open:
			return nil
		case <-ctx.Done():
			close(g.stopped)
			return ctx.Err()
		}
	})
	return g
}

func await(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(jobWait):
		require.FailNow(t, "timed out waiting for a signal")
	}
}

type jobEnv struct {
	owner   *pgxpool.Pool
	app     *pgxpool.Pool
	queries *sqlc.Queries
	userID  uuid.UUID
	clock   *testClock
	fetcher *jobFetcher
	logs    *syncBuffer
	service *briefing.Service
}

func newJobEnv(t *testing.T) *jobEnv {
	t.Helper()

	ownerURL := os.Getenv("DB_OWNER_URL")
	appURL := os.Getenv("DB_APP_URL")
	if ownerURL == "" || appURL == "" {
		if os.Getenv("CI") == "true" {
			require.FailNow(t, "DB_OWNER_URL and DB_APP_URL must be set in CI")
		}
		t.Skip("DB_OWNER_URL and DB_APP_URL are not set; skipping PostgreSQL integration test")
	}
	require.NoError(t, db.ValidateTestDatabaseURL(ownerURL))
	require.NoError(t, db.ValidateTestDatabaseURL(appURL))

	ctx := context.Background()
	owner, err := db.OpenPool(ctx, ownerURL)
	require.NoError(t, err)
	t.Cleanup(owner.Close)
	if pingErr := db.Ping(ctx, owner); pingErr != nil {
		if os.Getenv("CI") == "true" {
			require.NoError(t, pingErr)
		}
		t.Skipf("PostgreSQL is not reachable locally (%v); skipping integration test", pingErr)
	}
	app, err := db.OpenPool(ctx, appURL)
	require.NoError(t, err)
	t.Cleanup(app.Close)

	env := &jobEnv{
		owner:   owner,
		app:     app,
		queries: sqlc.New(app),
		userID:  uuid.Must(uuid.NewV7()),
		clock:   &testClock{now: utcTime(2026, time.December, 26, 9, 15)},
		fetcher: &jobFetcher{},
		logs:    &syncBuffer{},
	}
	env.exec(t, `
		DROP SCHEMA IF EXISTS app CASCADE;
		DROP SCHEMA IF EXISTS reference CASCADE;
		DROP TABLE IF EXISTS public.goose_db_version;
	`)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(env.logs)))
	_, err = db.LoadSeedFile(
		ctx, ownerURL, filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"), db.SeedOptions{},
	)
	require.NoError(t, err)
	_, err = env.queries.UpsertUser(ctx, sqlc.UpsertUserParams{
		ID: env.userID, OidcSub: "sub-worker", Email: "worker@example.test",
	})
	require.NoError(t, err)

	env.service = briefing.NewService(
		app, loadTestRules(t), env.fetcher, nil, "test", logging.NewWithLevel(env.logs, slog.LevelDebug),
	).WithClock(env.clock.Now)
	return env
}

func (e *jobEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	_, err := e.owner.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

// idleConfig sets the renewal and sweep intervals beyond a test. The sweep at the start still runs.
func idleConfig() briefing.JobConfig {
	return briefing.JobConfig{
		Workers:       1,
		PollInterval:  10 * time.Millisecond,
		LeaseTTL:      time.Hour,
		RenewInterval: time.Hour,
		SweepInterval: time.Hour,
		MaxAttempts:   3,
		MaxAge:        time.Hour,
		Retention:     time.Hour,
	}
}

type testWorker struct {
	*briefing.JobWorker

	registry *prometheus.Registry
	stop     func()
}

func (e *jobEnv) worker(cfg briefing.JobConfig) testWorker {
	registry := prometheus.NewRegistry()
	return testWorker{
		JobWorker: briefing.NewJobWorker(e.service, cfg, briefing.NewJobMetrics(registry)),
		registry:  registry,
		stop:      func() {},
	}
}

func (e *jobEnv) start(t *testing.T, cfg briefing.JobConfig) testWorker {
	t.Helper()

	worker := e.worker(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()
	worker.stop = sync.OnceFunc(func() {
		cancel()
		await(t, done)
	})
	t.Cleanup(worker.stop)
	return worker
}

// metric sums the counters or gauges of a name whose labels include all of the given ones.
func (w testWorker) metric(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()

	families, err := w.registry.Gather()
	require.NoError(t, err)
	total := 0.0
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, sample := range family.GetMetric() {
			matched := 0
			for _, label := range sample.GetLabel() {
				if want, ok := labels[label.GetName()]; ok && want == label.GetValue() {
					matched++
				}
			}
			if matched == len(labels) {
				total += sample.GetCounter().GetValue() + sample.GetGauge().GetValue()
			}
		}
	}
	return total
}

func (w testWorker) awaitDiscarded(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		return w.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": "discarded"}) > 0
	}, jobWait, jobPoll)
}

func (e *jobEnv) aircraft(t *testing.T) uuid.UUID {
	t.Helper()

	ctx := context.Background()
	typeID, regID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err := e.queries.CreateAircraftType(ctx, sqlc.CreateAircraftTypeParams{
		ID: typeID, UserID: e.userID, Code: "PA-TST", Name: "Synthetic Trainer",
	})
	require.NoError(t, err)
	_, err = e.queries.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
		ID: uuid.Must(uuid.NewV7()), TypeID: typeID, Code: "PA-TST", Name: "Synthetic Trainer",
		Data: []byte(`{}`), DataHash: fmt.Sprintf("%064d", 2),
	})
	require.NoError(t, err)
	_, err = e.queries.CreateRegistration(ctx, sqlc.CreateRegistrationParams{
		ID: regID, UserID: e.userID, Registration: "ZZ-TST1", TypeID: typeID, Active: true,
	})
	require.NoError(t, err)
	_, err = e.queries.CreateRegistrationRevision(ctx, sqlc.CreateRegistrationRevisionParams{
		ID: uuid.Must(uuid.NewV7()), RegistrationID: regID, Registration: "ZZ-TST1", TypeID: typeID,
		TypeCode: "PA-TST", Active: true, Data: []byte(`{}`), DataHash: fmt.Sprintf("%064d", 3),
	})
	require.NoError(t, err)
	return regID
}

func (e *jobEnv) flight(t *testing.T, aerodrome string, registrationID *uuid.UUID) uuid.UUID {
	t.Helper()

	flight, err := e.queries.CreateQuickCheckFlight(context.Background(), sqlc.CreateQuickCheckFlightParams{
		ID:              uuid.Must(uuid.NewV7()),
		UserID:          e.userID,
		TargetAerodrome: &aerodrome,
		EtdUtc:          e.clock.Now().Add(time.Hour),
		RegistrationID:  registrationID,
	})
	require.NoError(t, err)
	return flight.ID
}

func (e *jobEnv) enqueue(t *testing.T, w testWorker, flightID uuid.UUID) sqlc.AppBriefingJob {
	t.Helper()

	job, existing, err := w.EnqueueJob(context.Background(), e.userID, flightID, briefing.TriggerCreate)
	require.NoError(t, err)
	require.False(t, existing)
	return job
}

func (e *jobEnv) job(t *testing.T, id uuid.UUID) sqlc.AppBriefingJob {
	t.Helper()

	job := sqlc.AppBriefingJob{ID: id}
	require.NoError(t, e.app.QueryRow(context.Background(),
		`SELECT state, attempt, claimed_by, lease_until, error_code, snapshot_id
		 FROM app.briefing_job WHERE id = $1`, id,
	).Scan(&job.State, &job.Attempt, &job.ClaimedBy, &job.LeaseUntil, &job.ErrorCode, &job.SnapshotID))
	return job
}

func (e *jobEnv) awaitState(t *testing.T, id uuid.UUID, state string) sqlc.AppBriefingJob {
	t.Helper()

	require.Eventually(t, func() bool { return e.job(t, id).State == state }, jobWait, jobPoll,
		"job never reached %s", state)
	return e.job(t, id)
}

func (e *jobEnv) count(t *testing.T, sql string, args ...any) int64 {
	t.Helper()

	var n int64
	require.NoError(t, e.app.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

func (e *jobEnv) snapshots(t *testing.T, flightID uuid.UUID) int64 {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM app.briefing_snapshot WHERE flight_id = $1`, flightID)
}

func (e *jobEnv) sequence(t *testing.T, flightID uuid.UUID) int64 {
	t.Helper()
	return e.count(t, `SELECT seq FROM app.flight_briefing_sequence WHERE flight_id = $1`, flightID)
}

func (e *jobEnv) latest(t *testing.T, flightID uuid.UUID) briefing.SnapshotDetail {
	t.Helper()

	detail, err := e.service.GetFlight(context.Background(), e.userID, flightID)
	require.NoError(t, err)
	require.NotNil(t, detail.LatestSnapshot)
	return *detail.LatestSnapshot
}

func notCheckedItems(snapshot briefing.SnapshotDetail) string {
	items := make([]string, 0, len(snapshot.NotChecked))
	for _, entry := range snapshot.NotChecked {
		items = append(items, entry.Item)
	}
	return strings.Join(items, "\n")
}

func findingLines(findings []briefing.Finding) []string {
	lines := make([]string, len(findings))
	for i, f := range findings {
		f.ID, f.InputIDs = uuid.Nil, nil
		encoded, _ := json.Marshal(f)
		lines[i] = string(encoded)
	}
	return lines
}

func TestService_BriefingSequenceFollowsSnapshots(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	sequences := func(flightID uuid.UUID) int64 {
		return env.count(t,
			`SELECT COALESCE(sum(seq), 0) FROM app.flight_briefing_sequence WHERE flight_id = $1`, flightID)
	}

	created, err := env.service.CreateQuickCheck(ctx, env.userID, briefing.CreateQuickCheckParams{
		TargetAerodrome: "LZZ1", ETDUTC: env.clock.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	flightID := created.Flight.ID
	assert.Equal(t, int64(1), sequences(flightID))

	_, err = env.service.RefreshFlight(ctx, env.userID, flightID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), sequences(flightID))

	require.NoError(t, env.service.DeleteFlight(ctx, env.userID, flightID))
	assert.Zero(t, sequences(flightID))
}

func TestJobWorker_Enqueue(t *testing.T) {
	ctx := context.Background()

	t.Run("concurrent calls give one job", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(idleConfig())
		flightID := env.flight(t, "LZZ1", nil)

		var group sync.WaitGroup
		var jobs [2]sqlc.AppBriefingJob
		var existing [2]bool
		var errs [2]error
		for i := range jobs {
			group.Go(func() {
				jobs[i], existing[i], errs[i] = idle.EnqueueJob(ctx, env.userID, flightID, briefing.TriggerRefresh)
			})
		}
		group.Wait()

		require.NoError(t, errors.Join(errs[:]...))
		assert.Equal(t, jobs[0].ID, jobs[1].ID)
		assert.NotEqual(t, existing[0], existing[1])
		assert.Equal(t, int64(1), env.sequence(t, flightID))
	})

	t.Run("an overdue job is replaced", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		overdue := env.enqueue(t, idle, flightID)
		env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, overdue.ID)

		job := env.enqueue(t, idle, flightID)

		assert.NotEqual(t, overdue.ID, job.ID)
		assert.Equal(t, briefing.JobStateExpired, env.job(t, overdue.ID).State)
		assert.Equal(t, int64(2), env.sequence(t, flightID))
	})

	t.Run("flights with a route or an alternate are not claimed", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(idleConfig())
		registrationID := env.aircraft(t)
		withAlternate, withRoute := env.flight(t, "LZZ1", nil), env.flight(t, "LZZ1", &registrationID)
		env.exec(t, `UPDATE app.flight SET alternate_icao = 'LZZ2' WHERE id = $1`, withAlternate)
		routeID := uuid.Must(uuid.NewV7())
		env.exec(t, `INSERT INTO app.route (id, user_id, name, source_format, source_file, source_sha256)
			VALUES ($1, $2, 'test', 'gpx', '', '')`, routeID, env.userID)
		env.exec(
			t,
			`UPDATE app.flight SET target_aerodrome = NULL, route_id = $1 WHERE id = $2`,
			routeID,
			withRoute,
		)
		unclaimed := []sqlc.AppBriefingJob{env.enqueue(t, idle, withAlternate), env.enqueue(t, idle, withRoute)}
		next := env.enqueue(t, idle, env.flight(t, "LZZ1", nil))

		env.start(t, idleConfig())

		env.awaitState(t, next.ID, briefing.JobStateSucceeded)
		for _, queued := range unclaimed {
			job := env.job(t, queued.ID)
			assert.Equal(t, briefing.JobStateQueued, job.State)
			assert.Zero(t, job.Attempt)
		}
	})
}

func TestJobWorker_TransactionLimit(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	idle := env.worker(idleConfig())
	briefing.SetJobTxLimitForTest(idle.JobWorker, 200*time.Millisecond)
	flightID := env.flight(t, "LZZ1", nil)

	err := briefing.JobTxForTest(ctx, idle.JobWorker, func(txCtx context.Context, tx pgx.Tx) error {
		var pid int32
		require.NoError(t, tx.QueryRow(txCtx, `SELECT pg_backend_pid()`).Scan(&pid))
		_, err := tx.Exec(txCtx, `INSERT INTO app.briefing_snapshot
			(id, flight_id, version_no, trigger, overall, auto_direction, app_version)
			VALUES ($1, $2, 1, 'create', '{}', '{}', 'test')`, uuid.Must(uuid.NewV7()), flightID)
		require.NoError(t, err)
		// the process does nothing more, like a paused one: only the database can end the transaction
		require.Eventually(t, func() bool {
			return env.count(t, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, pid) == 0
		}, jobWait, jobPoll)
		return nil
	})

	require.Error(t, err)
	assert.Zero(t, env.snapshots(t, flightID))
}

func TestJobWorker_RunMatchesSynchronousPath(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)

	created, err := env.service.CreateQuickCheck(ctx, env.userID, briefing.CreateQuickCheckParams{
		TargetAerodrome: "LZZ1", ETDUTC: env.clock.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	flightID := created.Flight.ID
	synchronous, err := env.service.RefreshFlight(ctx, env.userID, flightID)
	require.NoError(t, err)

	idle := env.worker(idleConfig())
	queued, existing, err := idle.EnqueueJob(ctx, env.userID, flightID, briefing.TriggerRefresh)
	require.NoError(t, err)
	assert.False(t, existing)
	again, existing, err := idle.EnqueueJob(ctx, env.userID, flightID, briefing.TriggerRefresh)
	require.NoError(t, err)
	assert.True(t, existing)
	assert.Equal(t, queued.ID, again.ID)
	_, _, err = idle.EnqueueJob(ctx, uuid.Must(uuid.NewV7()), flightID, briefing.TriggerRefresh)
	require.ErrorIs(t, err, briefing.ErrFlightNotFound)
	before := env.sequence(t, flightID)

	worker := env.start(t, idleConfig())
	done := env.awaitState(t, queued.ID, briefing.JobStateSucceeded)
	worker.stop()

	latest := env.latest(t, flightID)
	require.NotNil(t, done.SnapshotID)
	assert.Equal(t, latest.ID, *done.SnapshotID)
	assert.Equal(t, briefing.TriggerRefresh, latest.Trigger)
	assert.Equal(t, int64(3), env.snapshots(t, flightID))
	assert.Equal(t, synchronous.LatestSnapshot.AutoDirection, latest.AutoDirection)
	assert.Equal(t, synchronous.LatestSnapshot.Overall, latest.Overall)
	assert.Equal(t, findingLines(synchronous.LatestSnapshot.Findings), findingLines(latest.Findings))
	assert.Equal(t, before+2, env.sequence(t, flightID), "claim and snapshot each raise the sequence once")
	assert.Equal(t, []bool{false, true, true}, env.fetcher.bypass)
	assert.Contains(t, env.logs.String(), queued.ID.String())
}

func TestJobWorker_RenewalExtendsTheLease(t *testing.T) {
	env := newJobEnv(t)
	cfg := idleConfig()
	cfg.RenewInterval = 10 * time.Millisecond
	fetch := env.fetcher.holdFirst()
	worker := env.start(t, cfg)

	job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
	await(t, fetch.entered)
	env.exec(
		t,
		`UPDATE app.briefing_job SET lease_until = clock_timestamp() + interval '1 minute' WHERE id = $1`,
		job.ID,
	)
	require.Eventually(t, func() bool {
		return env.count(t, `SELECT count(*) FROM app.briefing_job
			WHERE id = $1 AND lease_until > clock_timestamp() + interval '30 minutes'`, job.ID) == 1
	}, jobWait, jobPoll)

	close(fetch.open)
	assert.Equal(t, int32(1), env.awaitState(t, job.ID, briefing.JobStateSucceeded).Attempt)
}

func TestJobWorker_RunStopsWithItsLease(t *testing.T) {
	tests := []struct {
		name   string
		change func(cfg *briefing.JobConfig)
		expire bool
	}{
		{name: "when no renewal succeeded in time", change: func(cfg *briefing.JobConfig) {
			cfg.LeaseTTL = 200 * time.Millisecond
		}},
		{name: "when the job expired", change: func(cfg *briefing.JobConfig) {
			cfg.RenewInterval = 20 * time.Millisecond
		}, expire: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			cfg := idleConfig()
			tc.change(&cfg)
			worker := env.start(t, cfg)
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)
			if tc.expire {
				env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, job.ID)
			}

			await(t, held.stopped)
			worker.awaitDiscarded(t)
			assert.Zero(t, env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_ReclaimedJobRejectsTheLateRun(t *testing.T) {
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()

	dead := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	job := env.enqueue(t, dead, flightID)
	await(t, held.entered)
	env.exec(t, `UPDATE app.briefing_job SET lease_until = clock_timestamp() WHERE id = $1`, job.ID)

	cfg := idleConfig()
	cfg.SweepInterval = 20 * time.Millisecond
	other := env.start(t, cfg)
	done := env.awaitState(t, job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, int32(2), done.Attempt)
	assert.InDelta(t, 1, other.metric(t, "briefing_job_lease_reclaims_total", nil), 0)
	assert.InDelta(t, 1, other.metric(t, "briefing_job_attempts_total", map[string]string{"attempt": "2"}), 0)
	sequence := env.sequence(t, flightID)

	close(held.open)
	dead.awaitDiscarded(t)
	assert.Equal(t, int64(1), env.snapshots(t, flightID))
	assert.Equal(t, sequence, env.sequence(t, flightID))
	assert.Equal(t, done.SnapshotID, env.job(t, job.ID).SnapshotID)
}

func TestJobWorker_LateRunCannotFinishForTheNewHolder(t *testing.T) {
	env := newJobEnv(t)
	entered := make(chan struct{}, 2)
	gates := []chan struct{}{make(chan struct{}), make(chan struct{})}
	var calls atomic.Int32
	env.fetcher.setHook(func(ctx context.Context) error {
		gate := gates[calls.Add(1)-1]
		entered <- struct{}{}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	late := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	job := env.enqueue(t, late, flightID)
	await(t, entered)
	env.exec(t, `UPDATE app.briefing_job SET lease_until = clock_timestamp() WHERE id = $1`, job.ID)

	cfg := idleConfig()
	cfg.SweepInterval = 20 * time.Millisecond
	env.start(t, cfg)
	await(t, entered)

	close(gates[0])
	late.awaitDiscarded(t)
	assert.Zero(t, env.snapshots(t, flightID))
	held := env.job(t, job.ID)
	assert.Equal(t, briefing.JobStateRunning, held.State)
	assert.Equal(t, int32(2), held.Attempt)

	close(gates[1])
	env.awaitState(t, job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, int64(1), env.snapshots(t, flightID))
}

func TestJobWorker_Cancel(t *testing.T) {
	ctx := context.Background()

	t.Run("queued job is never run", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, idle, flightID)
		other := env.enqueue(t, idle, env.flight(t, "LZZ1", nil))

		require.ErrorIs(t, idle.CancelJob(ctx, uuid.Must(uuid.NewV7()), flightID, job.ID), briefing.ErrJobNotFound)
		require.NoError(t, idle.CancelJob(ctx, env.userID, flightID, job.ID))
		require.ErrorIs(t, idle.CancelJob(ctx, env.userID, flightID, job.ID), briefing.ErrJobNotFound)

		env.start(t, idleConfig())
		env.awaitState(t, other.ID, briefing.JobStateSucceeded)
		assert.Equal(t, briefing.JobStateCanceled, env.job(t, job.ID).State)
		assert.Zero(t, env.snapshots(t, flightID))
		assert.Equal(t, int64(2), env.sequence(t, flightID))
	})

	running := []struct {
		name string
		// renew is the renewal interval of the running worker
		renew time.Duration
		local bool
		// stops tells whether the run must end before its fetch does
		stops bool
	}{
		{name: "running job stops at once on the same worker", renew: time.Hour, local: true, stops: true},
		{name: "running job stops at the renewal of another worker", renew: 20 * time.Millisecond, stops: true},
		{name: "canceled run cannot finish", renew: time.Hour},
	}
	for _, tc := range running {
		t.Run(tc.name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			cfg := idleConfig()
			cfg.RenewInterval = tc.renew
			worker := env.start(t, cfg)
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)

			canceler := env.worker(idleConfig())
			if tc.local {
				canceler = worker
			}
			require.NoError(t, canceler.CancelJob(ctx, env.userID, flightID, job.ID))
			if tc.stops {
				await(t, held.stopped)
			} else {
				close(held.open)
			}

			worker.awaitDiscarded(t)
			assert.Equal(t, briefing.JobStateCanceled, env.job(t, job.ID).State)
			assert.Zero(t, env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_Expiry(t *testing.T) {
	tests := []struct {
		name      string
		remaining string
		snapshots int64
	}{
		{name: "just before the limit", remaining: "5 seconds", snapshots: 1},
		{name: "at the limit", remaining: "0 seconds"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			worker := env.start(t, idleConfig())
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)

			env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() + $1::interval WHERE id = $2`,
				tc.remaining, job.ID)
			close(held.open)

			if tc.snapshots > 0 {
				env.awaitState(t, job.ID, briefing.JobStateSucceeded)
			} else {
				worker.awaitDiscarded(t)
				cfg := idleConfig()
				cfg.SweepInterval = 20 * time.Millisecond
				env.start(t, cfg)
				env.awaitState(t, job.ID, briefing.JobStateExpired)
			}
			assert.Equal(t, tc.snapshots, env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_SkewedClockKeepsLeases(t *testing.T) {
	for name, skew := range map[string]time.Duration{"behind": -8760 * time.Hour, "ahead": 8760 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			env := newJobEnv(t)
			env.clock.Set(env.clock.Now().Add(skew))
			held := env.fetcher.holdFirst()
			cfg := idleConfig()
			cfg.SweepInterval = 5 * time.Millisecond
			worker := env.start(t, cfg)
			job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
			await(t, held.entered)

			assert.InDelta(t, cfg.LeaseTTL.Seconds(), env.count(t,
				`SELECT round(EXTRACT(EPOCH FROM lease_until - clock_timestamp()))::bigint
				 FROM app.briefing_job WHERE id = $1`, job.ID), 5)
			close(held.open)
			done := env.awaitState(t, job.ID, briefing.JobStateSucceeded)
			assert.Equal(t, int32(1), done.Attempt)
		})
	}
}

func TestJobWorker_InputsChangingDuringRun(t *testing.T) {
	ctx := context.Background()
	minimaID := uuid.Must(uuid.NewV7())
	pin := func(station string) func(*testing.T, *jobEnv, uuid.UUID) {
		return func(t *testing.T, env *jobEnv, _ uuid.UUID) {
			t.Helper()
			env.exec(t, `INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role)
				VALUES ($1, $2, 'LZZ1', $3, 'reference')`, uuid.Must(uuid.NewV7()), env.userID, station)
		}
	}

	tests := []struct {
		name    string
		change  func(t *testing.T, env *jobEnv, flightID uuid.UUID)
		attempt int32
		// state is the end of the job, succeeded when empty
		state string
		check func(t *testing.T, snapshot briefing.SnapshotDetail)
	}{
		{
			name: "minima are read at the end",
			change: func(t *testing.T, env *jobEnv, _ uuid.UUID) {
				t.Helper()
				data, err := json.Marshal(profiles.DefaultPersonalMinima())
				require.NoError(t, err)
				_, err = env.queries.CreatePersonalMinimaRevision(ctx, sqlc.CreatePersonalMinimaRevisionParams{
					ID: minimaID, UserID: env.userID, Data: data, DataHash: fmt.Sprintf("%064d", 1),
				})
				require.NoError(t, err)
			},
			attempt: 1,
			check: func(t *testing.T, snapshot briefing.SnapshotDetail) {
				t.Helper()
				var ids []uuid.UUID
				for _, ref := range snapshot.References {
					if ref.RefID != nil {
						ids = append(ids, *ref.RefID)
					}
				}
				assert.Contains(t, ids, minimaID)
			},
		},
		{
			name: "settings are read at the end",
			change: func(t *testing.T, env *jobEnv, _ uuid.UUID) {
				t.Helper()
				env.exec(t, `UPDATE app.settings SET etd_after_min_default = 123 WHERE user_id = $1`, env.userID)
			},
			attempt: 1,
			check: func(t *testing.T, snapshot briefing.SnapshotDetail) {
				t.Helper()
				assert.InDelta(t, 123, snapshot.FlightParams["etd_after_min"], 0)
			},
		},
		{
			name: "a station pin restarts the run", change: pin("LZZ9"), attempt: 2,
			check: func(t *testing.T, snapshot briefing.SnapshotDetail) {
				t.Helper()
				var stations []string
				for _, input := range snapshot.Inputs {
					if input.StationICAO != nil {
						stations = append(stations, *input.StationICAO)
					}
				}
				assert.Contains(t, stations, "LZZ9")
			},
		},
		{
			name: "a missing pinned station restarts the run", change: pin("LZZ7"), attempt: 2,
			check: func(t *testing.T, snapshot briefing.SnapshotDetail) {
				t.Helper()
				assert.Contains(t, notCheckedItems(snapshot), "LZZ7")
			},
		},
		{
			name: "the seed state restarts the run",
			change: func(t *testing.T, env *jobEnv, _ uuid.UUID) {
				t.Helper()
				env.exec(t, `UPDATE reference.source_manifest SET status = 'failed' WHERE source = 'seed'`)
			},
			attempt: 2,
			check: func(t *testing.T, snapshot briefing.SnapshotDetail) {
				t.Helper()
				assert.Contains(t, notCheckedItems(snapshot), "reference data (refresh failed)")
			},
		},
		{
			name: "an aerodrome leaving the seed restarts the run",
			change: func(t *testing.T, env *jobEnv, _ uuid.UUID) {
				t.Helper()
				env.exec(t, `UPDATE reference.source_manifest SET current_version_id = NULL WHERE source = 'seed'`)
			},
			attempt: 2,
			state:   briefing.JobStateFailed,
		},
		{
			name: "the flight restarts the run",
			change: func(t *testing.T, env *jobEnv, flightID uuid.UUID) {
				t.Helper()
				env.exec(t, `UPDATE app.flight SET etd_utc = etd_utc + interval '1 hour' WHERE id = $1`, flightID)
			},
			attempt: 2,
			check: func(t *testing.T, snapshot briefing.SnapshotDetail) {
				t.Helper()
				assert.Equal(t, "2026-12-26T11:15:00Z", snapshot.FlightParams["etd_utc"])
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			worker := env.start(t, idleConfig())
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)

			tc.change(t, env, flightID)
			close(held.open)

			state, snapshots := briefing.JobStateSucceeded, int64(1)
			if tc.state != "" {
				state, snapshots = tc.state, 0
			}
			done := env.awaitState(t, job.ID, state)
			assert.Equal(t, tc.attempt, done.Attempt)
			assert.Equal(t, snapshots, env.snapshots(t, flightID))
			if tc.check != nil {
				tc.check(t, env.latest(t, flightID))
			}
		})
	}
}

func TestJobWorker_AircraftDeletedDuringRun(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)

	regID := env.aircraft(t)
	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", &regID)
	job := env.enqueue(t, worker, flightID)
	await(t, held.entered)

	rows, err := env.queries.SoftDeleteRegistration(ctx, sqlc.SoftDeleteRegistrationParams{
		ID: regID, UserID: env.userID,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	close(held.open)

	env.awaitState(t, job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, "ZZ-TST1", env.latest(t, flightID).FlightParams["registration"])
}

func TestJobWorker_IncompleteRunsNeverRateGreen(t *testing.T) {
	t.Run("departure window ending during the run", func(t *testing.T) {
		env := newJobEnv(t)
		held := env.fetcher.holdFirst()
		worker := env.start(t, idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		env.exec(t, `UPDATE app.flight SET etd_utc = $1, etd_after_min = 1 WHERE id = $2`, env.clock.Now(), flightID)
		job := env.enqueue(t, worker, flightID)
		await(t, held.entered)

		// the weather stays fresh, only the window ends
		env.clock.Set(env.clock.Now().Add(2 * time.Minute))
		close(held.open)

		env.awaitState(t, job.ID, briefing.JobStateSucceeded)
		snapshot := env.latest(t, flightID)
		assert.Equal(t, briefing.RatingPurple, snapshot.Overall.Rating)
		require.NotNil(t, snapshot.Overall.SubType)
		assert.Equal(t, briefing.SubTypeIncomplete, *snapshot.Overall.SubType)
		assert.True(t, hasNotCheckedEntry(
			snapshot.NotChecked, briefing.ReasonStale, "departure window has already ended",
		))
	})

	t.Run("weather turning stale during the run", func(t *testing.T) {
		env := newJobEnv(t)
		held := env.fetcher.holdFirst()
		worker := env.start(t, idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		env.exec(t, `UPDATE app.flight SET etd_utc = $1 WHERE id = $2`, env.clock.Now().Add(4*time.Hour), flightID)
		job := env.enqueue(t, worker, flightID)
		await(t, held.entered)

		env.clock.Set(env.clock.Now().Add(2 * time.Hour))
		close(held.open)

		env.awaitState(t, job.ID, briefing.JobStateSucceeded)
		snapshot := env.latest(t, flightID)
		assert.NotEqual(t, briefing.RatingGreen, snapshot.Overall.Rating)
		var metars []string
		for _, input := range snapshot.Inputs {
			if input.Source == "metar" {
				metars = append(metars, input.Status)
			}
		}
		require.NotEmpty(t, metars)
		assert.NotContains(t, metars, briefing.InputStatusOK)
		assert.Contains(t, metars, briefing.InputStatusStale)
	})

	t.Run("failed weather", func(t *testing.T) {
		env := newJobEnv(t)
		env.fetcher.setHook(func(context.Context) error { return errors.New("upstream down") })
		worker := env.start(t, idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, worker, flightID)

		env.awaitState(t, job.ID, briefing.JobStateSucceeded)
		snapshot := env.latest(t, flightID)
		assert.NotEqual(t, briefing.RatingGreen, snapshot.Overall.Rating)
		assert.True(t, hasNotCheckedEntry(
			snapshot.NotChecked, briefing.ReasonMissing, "LZZ1 METAR (could not be checked)",
		))
	})
}

func TestJobWorker_FailingRuns(t *testing.T) {
	t.Run("a panic is retried", func(t *testing.T) {
		env := newJobEnv(t)
		var once sync.Once
		env.fetcher.setHook(func(context.Context) error {
			once.Do(func() { panic("secret weather text") })
			return nil
		})
		worker := env.start(t, idleConfig())
		job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))

		done := env.awaitState(t, job.ID, briefing.JobStateSucceeded)
		assert.Equal(t, int32(2), done.Attempt)
		assert.Contains(t, env.logs.String(), "briefing job run panicked")
		assert.NotContains(t, env.logs.String(), "secret weather text")
	})

	t.Run("exhausted attempts fail without a snapshot", func(t *testing.T) {
		env := newJobEnv(t)
		env.fetcher.setHook(func(context.Context) error { panic("always") })
		worker := env.start(t, idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, worker, flightID)

		done := env.awaitState(t, job.ID, briefing.JobStateFailed)
		assert.Equal(t, int32(3), done.Attempt)
		assert.Equal(t, briefing.JobErrorInternal, *done.ErrorCode)
		assert.Zero(t, env.snapshots(t, flightID))
		assert.Equal(t, int64(7), env.sequence(t, flightID), "enqueue, three claims and three ends")
	})

	t.Run("an aerodrome missing from the seed fails at once", func(t *testing.T) {
		env := newJobEnv(t)
		worker := env.start(t, idleConfig())
		job := env.enqueue(t, worker, env.flight(t, "LZZ7", nil))

		done := env.awaitState(t, job.ID, briefing.JobStateFailed)
		assert.Equal(t, int32(1), done.Attempt)
		assert.Equal(t, briefing.JobErrorAerodromeNotFound, *done.ErrorCode)
	})
}

func TestJobWorker_ShutdownReleasesLeases(t *testing.T) {
	tests := []struct {
		name        string
		maxAttempts int32
		overdue     bool
		state       string
		errorCode   string
	}{
		{name: "with attempts left", maxAttempts: 3, state: briefing.JobStateQueued},
		{
			name: "on the last attempt", maxAttempts: 1,
			state: briefing.JobStateFailed, errorCode: briefing.JobErrorWorkerShutdown,
		},
		{name: "of an overdue job", maxAttempts: 1, overdue: true, state: briefing.JobStateExpired},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			cfg := idleConfig()
			cfg.MaxAttempts = tc.maxAttempts
			worker := env.start(t, cfg)
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)

			if tc.overdue {
				env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, job.ID)
			}

			worker.stop()

			released := env.job(t, job.ID)
			assert.Equal(t, tc.state, released.State)
			if tc.errorCode == "" {
				assert.Nil(t, released.ErrorCode)
			} else if assert.NotNil(t, released.ErrorCode) {
				assert.Equal(t, tc.errorCode, *released.ErrorCode)
			}
			assert.Nil(t, released.ClaimedBy)
			assert.Nil(t, released.LeaseUntil)
			assert.Equal(t, int64(3), env.sequence(t, flightID))
			assert.Zero(t, env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_SweeperCleansUpAndMeasures(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	idle := env.worker(idleConfig())
	oldFlight, keptFlight := env.flight(t, "LZZ1", nil), env.flight(t, "LZZ1", nil)
	old, kept := env.enqueue(t, idle, oldFlight), env.enqueue(t, idle, keptFlight)
	require.NoError(t, idle.CancelJob(ctx, env.userID, oldFlight, old.ID))
	require.NoError(t, idle.CancelJob(ctx, env.userID, keptFlight, kept.ID))
	env.exec(t, `UPDATE app.briefing_job SET retain_until = clock_timestamp() WHERE id = $1`, old.ID)

	// without a free attempt the job stays queued and is measured
	waiting := env.enqueue(t, idle, env.flight(t, "LZZ1", nil))
	env.exec(t, `UPDATE app.briefing_job SET attempt = 3 WHERE id = $1`, waiting.ID)
	cfg := idleConfig()
	cfg.SweepInterval = 10 * time.Millisecond
	worker := env.start(t, cfg)

	require.Eventually(t, func() bool {
		return env.count(t, `SELECT count(*) FROM app.briefing_job WHERE id = $1`, old.ID) == 0 &&
			worker.metric(t, "briefing_job_queue_depth", nil) == 1 &&
			worker.metric(t, "briefing_job_oldest_queued_age_seconds", nil) > 0
	}, jobWait, jobPoll)
	assert.Equal(t, briefing.JobStateCanceled, env.job(t, kept.ID).State)
	assert.Equal(t, briefing.JobStateQueued, env.job(t, waiting.ID).State)
}

func TestJobWorker_FlightDeletedWhileRunFinishes(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	entered, open := make(chan struct{}), make(chan struct{})
	env.fetcher.setHook(func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-open:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	cfg := idleConfig()
	cfg.RenewInterval = time.Millisecond
	cfg.SweepInterval = 5 * time.Millisecond
	worker := env.start(t, cfg)

	release := func() {
		t.Helper()
		select {
		case open <- struct{}{}:
		case <-time.After(jobWait):
			require.FailNow(t, "the run stopped waiting for its release")
		}
	}
	deleted := make(chan error, 1)
	remove := func(flightID uuid.UUID) { deleted <- env.service.DeleteFlight(ctx, env.userID, flightID) }
	awaitDeletion := func() {
		t.Helper()
		select {
		case err := <-deleted:
			require.NoError(t, err)
		case <-time.After(jobWait):
			require.FailNow(t, "timed out waiting for the deletion")
		}
	}

	const rounds = 30
	for i := range rounds {
		flightID := env.flight(t, "LZZ1", nil)
		env.enqueue(t, worker, flightID)
		await(t, entered)

		if i%2 == 0 {
			go remove(flightID)
			release()
		} else {
			release()
			go remove(flightID)
		}
		awaitDeletion()
	}

	// the seed lock holds the final transaction after it locked the flight
	flightID := env.flight(t, "LZZ1", nil)
	env.enqueue(t, worker, flightID)
	await(t, entered)
	blocker, err := env.owner.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(ctx) }()
	var blockerPID int32
	require.NoError(t, blocker.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID))
	_, err = blocker.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, db.SeedAdvisoryLockKey)
	require.NoError(t, err)
	blockedBy := func(pid int32) int32 {
		var blocked int32
		require.NoError(t, env.owner.QueryRow(ctx, `SELECT COALESCE(min(pid), 0) FROM pg_stat_activity
			WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&blocked))
		return blocked
	}

	release()
	var finalPID int32
	require.Eventually(t, func() bool {
		finalPID = blockedBy(blockerPID)
		return finalPID != 0
	}, jobWait, jobPoll)
	go remove(flightID)
	require.Eventually(t, func() bool { return blockedBy(finalPID) != 0 }, jobWait, jobPoll)
	require.NoError(t, blocker.Rollback(ctx))
	awaitDeletion()

	require.Eventually(t, func() bool {
		return worker.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": "discarded"})+
			worker.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": "succeeded"}) == rounds+1
	}, jobWait, jobPoll)
	worker.stop()
	assert.Zero(t, env.count(t, `SELECT (SELECT count(*) FROM app.briefing_job) +
		(SELECT count(*) FROM app.briefing_snapshot) + (SELECT count(*) FROM app.flight_briefing_sequence)`))
	assert.NotContains(t, env.logs.String(), `"level":"ERROR"`)
	assert.NotContains(t, env.logs.String(), "deadlock")
}
