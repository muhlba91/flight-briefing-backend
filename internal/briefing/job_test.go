package briefing_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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

// jobFetcher answers every station with calm weather. A run fetches each station on its own: the hook runs
// before the fetch of the target station LZZ1, so once per run, and can wait or fail it. down fails every fetch.
type jobFetcher struct {
	mu   sync.Mutex
	hook func(ctx context.Context) error
	down error
	// missing names one report which fails, as kind:station
	missing string
	// unreachable holds the reports whose fetch fails as in an outage, as kind:station
	unreachable []string
	// empty holds the reports the source has none of, as kind:station
	empty []string
	// raw replaces the text of a report, by kind:station
	raw   map[string]string
	calls int
}

func (f *jobFetcher) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	f.mu.Lock()
	f.calls++
	hook := f.hook
	hookErr, missing, empty, texts := f.down, f.missing, f.empty, f.raw
	unreachable := f.unreachable
	f.mu.Unlock()

	results := make([]weather.FetchResult, len(reqs))
	errs := make([]error, len(reqs))
	if hook != nil && reqs[0].StationICAO == "LZZ1" {
		hookErr = errors.Join(hookErr, hook(ctx))
	}
	for i, req := range reqs {
		// the request for the TAF valid now has a key of its own
		kind := req.Kind
		if !req.ReplacedAt.IsZero() {
			kind = "replaced"
		}
		key := kind + ":" + req.StationICAO
		if hookErr != nil {
			errs[i] = hookErr
			continue
		}
		if req.Kind+":"+req.StationICAO == missing {
			errs[i] = errors.New("report unavailable")
			continue
		}
		if slices.Contains(unreachable, key) {
			errs[i] = weather.ErrUpstreamUnreachable
			continue
		}
		if slices.Contains(empty, req.Kind+":"+req.StationICAO) {
			results[i] = weather.FetchResult{
				StationICAO: req.StationICAO,
				Kind:        req.Kind,
				Status:      weather.FetchStatusEmpty,
				FetchedAt:   utcTime(2026, time.December, 26, 9, 15),
			}
			continue
		}
		raw := fmt.Sprintf("METAR %s 260900Z 27006KT 9999 FEW045 04/M02 Q1022", req.StationICAO)
		if req.Kind == weather.FetchKindTaf {
			raw = fmt.Sprintf("TAF %s 260800Z 2609/2618 27007KT 9999 SCT045", req.StationICAO)
		}
		if text, ok := texts[key]; ok {
			raw = text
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

// gate holds the target fetch of the first run until it is opened or the context of the run ends.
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

// testingT is the test itself, or the collector of an eventually condition, which runs in its own goroutine.
type testingT interface {
	require.TestingT
	Helper()
}

// eventually waits for a condition. The condition gets its own testingT, so that a helper in it does not end the
// test from another goroutine.
func eventually(t *testing.T, condition func(t testingT) bool, msgAndArgs ...any) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.True(c, condition(c))
	}, jobWait, jobPoll, msgAndArgs...)
}

func (e *jobEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	_, err := e.owner.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

// idleConfig sets the renewal and sweep intervals beyond a test. The sweep at the start still runs.
func idleConfig() briefing.JobConfig {
	return briefing.JobConfig{
		Workers:          1,
		PollInterval:     10 * time.Millisecond,
		LeaseTTL:         time.Hour,
		RenewInterval:    time.Hour,
		SweepInterval:    time.Hour,
		MaxAttempts:      3,
		MaxAge:           time.Hour,
		Retention:        time.Hour,
		MaxQueuedPerUser: 5,
		MaxQueued:        50,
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

	return startWorker(t, e.worker(cfg))
}

func startWorker(t *testing.T, worker testWorker) testWorker {
	t.Helper()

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
func (w testWorker) metric(t testingT, name string, labels map[string]string) float64 {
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
	eventually(t, func(t testingT) bool {
		return w.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": "discarded"}) > 0
	})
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

func (e *jobEnv) job(t testingT, id uuid.UUID) sqlc.AppBriefingJob {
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

	eventually(t, func(t testingT) bool { return e.job(t, id).State == state },
		"job never reached %s", state)
	return e.job(t, id)
}

func (e *jobEnv) count(t testingT, sql string, args ...any) int64 {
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

func TestService_BriefingSequenceFollowsSnapshots(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	sequences := func(flightID uuid.UUID) int64 {
		return env.count(t,
			`SELECT COALESCE(sum(seq), 0) FROM app.flight_briefing_sequence WHERE flight_id = $1`, flightID)
	}
	worker := env.start(t, idleConfig())

	created, err := worker.CreateQuickCheck(ctx, env.userID, briefing.CreateQuickCheckParams{
		TargetAerodrome: "LZZ1", ETDUTC: env.clock.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	flightID := created.Flight.ID
	env.awaitState(t, created.Flight.Job.ID, briefing.JobStateSucceeded)
	// enqueue, claim, one progress write before and one per station, snapshot
	perRun := int64(4 + len(env.progress(t, created.Flight.Job.ID).Stations))
	assert.Equal(t, perRun, sequences(flightID))

	refreshed, _, err := worker.RefreshFlight(ctx, env.userID, flightID)
	require.NoError(t, err)
	env.awaitState(t, refreshed.Flight.Job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, 2*perRun, sequences(flightID))

	require.NoError(t, env.service.DeleteFlight(ctx, env.userID, flightID))
	assert.Zero(t, sequences(flightID))
}

func (e *jobEnv) progress(t testingT, id uuid.UUID) briefing.JobProgress {
	t.Helper()

	progress, err := e.loadProgress(context.Background(), id)
	require.NoError(t, err)
	return progress
}

// loadProgress is for goroutines other than the one of the test, which may not end it.
func (e *jobEnv) loadProgress(ctx context.Context, id uuid.UUID) (briefing.JobProgress, error) {
	var stored []byte
	var progress briefing.JobProgress
	if err := e.app.QueryRow(ctx, `SELECT progress FROM app.briefing_job WHERE id = $1`, id).Scan(&stored); err != nil {
		return progress, err
	}
	return progress, json.Unmarshal(stored, &progress)
}

// awaitHeldTarget waits until every station but the held target is reported.
func (e *jobEnv) awaitHeldTarget(t *testing.T, id uuid.UUID) briefing.JobProgress {
	t.Helper()

	var progress briefing.JobProgress
	eventually(t, func(t testingT) bool {
		progress = e.progress(t, id)
		pending := 0
		for _, station := range progress.Stations {
			if station.Status == briefing.StationStatusPending {
				pending++
			}
		}
		return pending == 1
	})
	return progress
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
}

func TestJobWorker_TransactionLimit(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	flightID := env.flight(t, "LZZ1", nil)

	cfg := env.app.Config()
	cfg.ConnConfig.RuntimeParams["transaction_timeout"] = "200"
	short, shortErr := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, shortErr)
	t.Cleanup(short.Close)

	err := db.WithTx(ctx, short, func(txCtx context.Context, tx pgx.Tx) error {
		var pid int32
		require.NoError(t, tx.QueryRow(txCtx, `SELECT pg_backend_pid()`).Scan(&pid))
		_, err := tx.Exec(txCtx, `INSERT INTO app.briefing_snapshot
			(id, flight_id, version_no, trigger, overall, auto_direction, app_version)
			VALUES ($1, $2, 1, 'create', '{}', '{}', 'test')`, uuid.Must(uuid.NewV7()), flightID)
		require.NoError(t, err)
		// the process does nothing more, like a paused one: only the database can end the transaction
		eventually(t, func(t testingT) bool {
			return env.count(t, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, pid) == 0
		})
		return nil
	})

	require.ErrorIs(t, err, db.ErrTxLimit)
	assert.Zero(t, env.snapshots(t, flightID))
}

func TestJobWorker_RunRatesQuickCheck(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)

	first := env.start(t, idleConfig())
	created, err := first.CreateQuickCheck(ctx, env.userID, briefing.CreateQuickCheckParams{
		TargetAerodrome: "LZZ1", ETDUTC: env.clock.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	flightID := created.Flight.ID
	env.awaitState(t, created.Flight.Job.ID, briefing.JobStateSucceeded)
	first.stop()
	assertGoldenQuickCheck(t, env.latest(t, flightID))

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
	assert.Equal(t, int64(2), env.snapshots(t, flightID))
	assertGoldenQuickCheck(t, latest)
	stations := len(env.progress(t, queued.ID).Stations)
	assert.Equal(t, before+int64(3+stations), env.sequence(t, flightID),
		"claim, progress and snapshot each raise the sequence once")
	assert.Contains(t, env.logs.String(), queued.ID.String())
}

func assertGoldenQuickCheck(t *testing.T, snapshot briefing.SnapshotDetail) {
	t.Helper()

	incomplete := briefing.SubTypeIncomplete
	direction := briefing.Direction{Rating: briefing.RatingPurple, SubType: &incomplete}
	assert.Equal(t, direction, snapshot.AutoDirection)
	assert.Equal(t, direction, snapshot.Overall)

	findings := make([]string, 0, len(snapshot.Findings))
	for _, f := range snapshot.Findings {
		findings = append(findings, fmt.Sprintf("%s %s %s", *f.CheckCode, *f.Rating, f.Reason))
	}
	assert.Equal(t, []string{
		"crosswind purple XW 1 kt RWY 27 within personal limit; aircraft crosswind limit not provided (LZZ1 TAF)",
		"thunderstorm green No thunderstorm/cb at LZZ1 (LZZ1 METAR)",
		"freezing_precip green No freezing precipitation at LZZ1 (LZZ1 METAR)",
		"ceiling green CIG FEW045 at LZZ1 (LZZ1 METAR)",
		"visibility green VIS >= 10 km at LZZ1 (LZZ1 METAR)",
		"dewpoint_spread green Temp/dewpoint spread 6.0 C (LZZ1 METAR)",
		"tailwind green TW 0 kt RWY 27 within limits (LZZ1 METAR)",
		"surface_wind green Surface wind 7 kt within limits (LZZ1 TAF)",
		"gust_spread green Gust spread 0 kt within limits (LZZ1 METAR)",
		"daylight green Landing 1115Z is 4 h 21 min before sunset (1536Z) at LZZ1",
	}, findings)

	notChecked := make([]string, 0, len(snapshot.NotChecked))
	for _, entry := range snapshot.NotChecked {
		notChecked = append(notChecked, entry.Reason+" "+entry.Item)
	}
	later := []string{
		"Winds aloft and segment headwind", "Ridge-level wind", "En-route cloud base",
		"Freezing level with visible moisture", "Planned altitude vs aircraft capability", "SIGMETs", "Fuel plan",
		"Flight plan requirement check", "Rule-based awareness notes", "Preparation checklists",
		"Multi-day weather outlook", "Briefing confidence score", "Weight and balance",
		"Takeoff and landing runway performance", "Terrain clearance",
		"Airspace intersection and class E cloud clearance", "Radio frequency card", "NOTAMs",
		"Official synoptic products (GAFOR, SWC, AUP) and advisory summary",
	}
	expected := []string{"not_provided aircraft crosswind limit"}
	for _, item := range later {
		expected = append(expected, briefing.ReasonLaterPhase+" "+item)
	}
	assert.Equal(t, expected, notChecked)

	inputs := make([]string, 0, len(snapshot.Inputs))
	for _, input := range snapshot.Inputs {
		inputs = append(inputs, input.Source+" "+*input.StationICAO+" "+input.Status)
	}
	assert.Subset(t, inputs, []string{"metar LZZ1 ok", "taf LZZ1 ok", "metar LZZ8 ok"})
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
	eventually(t, func(t testingT) bool {
		return env.count(t, `SELECT count(*) FROM app.briefing_job
			WHERE id = $1 AND lease_until > clock_timestamp() + interval '30 minutes'`, job.ID) == 1
	})

	close(fetch.open)
	assert.Equal(t, int32(1), env.awaitState(t, job.ID, briefing.JobStateSucceeded).Attempt)
}

func TestJobWorker_BlockedStatementsEndAtTheLimit(t *testing.T) {
	ctx := context.Background()

	t.Run("a renewal is tried again", func(t *testing.T) {
		env := newJobEnv(t)
		cfg := idleConfig()
		cfg.RenewInterval = 20 * time.Millisecond
		held := env.fetcher.holdFirst()
		worker := env.worker(cfg)
		briefing.SetJobTxLimitForTest(worker.JobWorker, time.Second)
		startWorker(t, worker)
		job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
		await(t, held.entered)

		blocker, err := env.owner.Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = blocker.Rollback(ctx) }()
		_, err = blocker.Exec(ctx, `SELECT id FROM app.briefing_job WHERE id = $1 FOR UPDATE`, job.ID)
		require.NoError(t, err)
		eventually(t, func(testingT) bool {
			return strings.Contains(env.logs.String(), "failed to renew briefing job lease")
		})
		require.NoError(t, blocker.Rollback(ctx))

		close(held.open)
		assert.Equal(t, int32(1), env.awaitState(t, job.ID, briefing.JobStateSucceeded).Attempt)
	})

	t.Run("a run does not wait for its inputs", func(t *testing.T) {
		env := newJobEnv(t)
		idle := env.worker(idleConfig())
		briefing.SetJobTxLimitForTest(idle.JobWorker, 100*time.Millisecond)
		job := env.enqueue(t, idle, env.flight(t, "LZZ1", nil))

		for _, table := range []string{"app.flight", "reference.aerodrome"} {
			blocker, err := env.owner.Begin(ctx)
			require.NoError(t, err)
			_, err = blocker.Exec(ctx, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
			require.NoError(t, err)
			waitCtx, cancel := context.WithTimeout(ctx, jobWait)
			err = briefing.PrepareRunForTest(waitCtx, idle.JobWorker, job)
			require.ErrorIs(t, err, context.DeadlineExceeded, table)
			require.NoError(t, waitCtx.Err(), table)
			cancel()
			require.NoError(t, blocker.Rollback(ctx))
		}
	})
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

func TestJobWorker_SweepStopsTheSweptRun(t *testing.T) {
	for name, tc := range map[string]struct{ column, state string }{
		"lease ran out": {"lease_until", briefing.JobStateSucceeded},
		"job expired":   {"expires_at", briefing.JobStateExpired},
	} {
		t.Run(name, func(t *testing.T) {
			env := newJobEnv(t)
			held := env.fetcher.holdFirst()
			cfg := idleConfig()
			// a second runner can claim the next attempt while the swept one still runs
			cfg.Workers = 2
			cfg.SweepInterval = 20 * time.Millisecond
			worker := env.start(t, cfg)
			flightID := env.flight(t, "LZZ1", nil)
			job := env.enqueue(t, worker, flightID)
			await(t, held.entered)
			env.exec(t, `UPDATE app.briefing_job SET `+tc.column+` = clock_timestamp() WHERE id = $1`, job.ID)

			await(t, held.stopped)
			env.awaitState(t, job.ID, tc.state)
			worker.awaitDiscarded(t)
			if tc.state == briefing.JobStateExpired {
				assert.InDelta(t, 1, worker.metric(t, "briefing_job_outcomes_total",
					map[string]string{"outcome": tc.state}), 0)
			}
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
	progress, sequence := env.awaitHeldTarget(t, job.ID), env.sequence(t, flightID)

	close(gates[0])
	late.awaitDiscarded(t)
	assert.Zero(t, env.snapshots(t, flightID))
	assert.Equal(t, progress, env.progress(t, job.ID), "a lost claim writes no progress")
	assert.Equal(t, sequence, env.sequence(t, flightID))
	held := env.job(t, job.ID)
	assert.Equal(t, briefing.JobStateRunning, held.State)
	assert.Equal(t, int32(2), held.Attempt)

	close(gates[1])
	env.awaitState(t, job.ID, briefing.JobStateSucceeded)
	assert.Equal(t, int64(1), env.snapshots(t, flightID))
}

func TestBriefingJobQueries_RejectAnotherClaim(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
	await(t, held.entered)
	claimed := env.job(t, job.ID)
	require.NotNil(t, claimed.ClaimedBy)

	for _, claim := range []struct {
		name    string
		by      string
		attempt int32
	}{
		{name: "another worker", by: "other", attempt: claimed.Attempt},
		{name: "an earlier attempt of the same worker", by: *claimed.ClaimedBy, attempt: claimed.Attempt - 1},
	} {
		t.Run(claim.name, func(t *testing.T) {
			writes := map[string]func() (int64, error){
				"progress": func() (int64, error) {
					return env.queries.SetBriefingJobProgress(ctx, sqlc.SetBriefingJobProgressParams{
						Progress: []byte(`{}`), ID: job.ID, ClaimedBy: claim.by, Attempt: claim.attempt,
					})
				},
				"renew": func() (int64, error) {
					return env.queries.RenewBriefingJobLease(ctx, sqlc.RenewBriefingJobLeaseParams{
						LeaseSeconds: 1, ID: job.ID, ClaimedBy: claim.by, Attempt: claim.attempt,
					})
				},
				"requeue": func() (int64, error) {
					_, err := env.queries.RequeueBriefingJob(ctx, sqlc.RequeueBriefingJobParams{
						RetentionSeconds: 1, ID: job.ID, ClaimedBy: claim.by, Attempt: claim.attempt,
					})
					if errors.Is(err, pgx.ErrNoRows) {
						return 0, nil
					}
					return 1, err
				},
				"fail": func() (int64, error) {
					return env.queries.FailBriefingJob(ctx, sqlc.FailBriefingJobParams{
						ErrorCode: "error", RetentionSeconds: 1, ID: job.ID,
						ClaimedBy: claim.by, Attempt: claim.attempt,
					})
				},
				"succeed": func() (int64, error) {
					return env.queries.FinishBriefingJobSucceeded(ctx, sqlc.FinishBriefingJobSucceededParams{
						RetentionSeconds: 1, ID: job.ID, ClaimedBy: claim.by, Attempt: claim.attempt,
					})
				},
			}
			for name, write := range writes {
				rows, err := write()
				require.NoError(t, err, name)
				assert.Zero(t, rows, name)
			}
		})
	}

	close(held.open)
	env.awaitState(t, job.ID, briefing.JobStateSucceeded)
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

	t.Run("an overdue refresh expires and stays failed", func(t *testing.T) {
		env := newJobEnv(t)
		first := env.start(t, idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		env.awaitState(t, env.enqueue(t, first, flightID).ID, briefing.JobStateSucceeded)
		first.stop()
		idle := env.worker(idleConfig())
		job := env.enqueue(t, idle, flightID)
		env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, job.ID)

		require.NoError(t, idle.CancelJob(ctx, env.userID, flightID, job.ID))

		assert.Equal(t, briefing.JobStateExpired, env.job(t, job.ID).State)
		status, err := env.service.GetBriefingStatus(ctx, env.userID, flightID)
		require.NoError(t, err)
		assert.True(t, status.RefreshFailed)
		for outcome, want := range map[string]float64{briefing.JobStateExpired: 1, briefing.JobStateCanceled: 0} {
			assert.InDelta(t, want,
				idle.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": outcome}), 0, outcome)
		}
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

func TestJobWorker_NoReferenceDataIsRetried(t *testing.T) {
	env := newJobEnv(t)
	cfg := idleConfig()
	worker := env.worker(cfg)
	job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
	env.exec(t, `UPDATE reference.source_manifest SET current_version_id = NULL`)

	env.start(t, cfg)

	done := env.awaitState(t, job.ID, briefing.JobStateFailed)
	assert.Equal(t, cfg.MaxAttempts, done.Attempt)
	require.NotNil(t, done.ErrorCode)
	assert.Equal(t, briefing.JobErrorInternal, *done.ErrorCode)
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
			name: "the reference data leaving the database is retried",
			change: func(t *testing.T, env *jobEnv, _ uuid.UUID) {
				t.Helper()
				env.exec(t, `UPDATE reference.source_manifest SET current_version_id = NULL WHERE source = 'seed'`)
			},
			attempt: 3,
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

func TestJobWorker_UnverifiedAircraftRevisionDuringRun(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	regID := env.aircraft(t)
	env.exec(t, `UPDATE app.aircraft_type_revision SET status = 'confirmed', confirmed_at = now(),
		data = '{"limitations": {"max_demonstrated_crosswind_kt": 17}}'`)
	flightID := env.flight(t, "LZZ1", &regID)
	crosswind := func() string {
		t.Helper()
		for _, finding := range env.latest(t, flightID).Findings {
			if finding.CheckCode != nil && *finding.CheckCode == "crosswind" {
				return *finding.Rating
			}
		}
		require.FailNow(t, "no crosswind finding")
		return ""
	}
	typeUnverified := func() bool {
		t.Helper()
		return slices.ContainsFunc(env.latest(t, flightID).References, func(ref briefing.SnapshotReference) bool {
			return strings.HasPrefix(ref.Label, "aircraft_type:") && ref.Unverified
		})
	}

	first := env.start(t, idleConfig())
	env.awaitState(t, env.enqueue(t, first, flightID).ID, briefing.JobStateSucceeded)
	first.stop()
	require.Equal(t, briefing.RatingGreen, crosswind())
	require.False(t, typeUnverified())

	held := env.fetcher.holdFirst()
	worker := env.start(t, idleConfig())
	job := env.enqueue(t, worker, flightID)
	await(t, held.entered)
	var typeID uuid.UUID
	require.NoError(t, env.owner.QueryRow(ctx, `SELECT id FROM app.aircraft_type`).Scan(&typeID))
	_, err := env.queries.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
		ID: uuid.Must(uuid.NewV7()), TypeID: typeID, Code: "PA-TST", Name: "Synthetic Trainer",
		Data:     []byte(`{"limitations": {"max_demonstrated_crosswind_kt": 17}}`),
		DataHash: fmt.Sprintf("%064d", 4),
	})
	require.NoError(t, err)
	close(held.open)
	env.awaitState(t, job.ID, briefing.JobStateSucceeded)

	assert.Equal(t, briefing.RatingPurple, crosswind())
	assert.True(t, typeUnverified())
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
		env.fetcher.down = errors.New("upstream down")
		worker := env.start(t, idleConfig())
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, worker, flightID)

		env.awaitState(t, job.ID, briefing.JobStateSucceeded)
		snapshot := env.latest(t, flightID)
		assert.NotEqual(t, briefing.RatingGreen, snapshot.Overall.Rating)
		assert.True(t, hasNotCheckedEntry(
			snapshot.NotChecked,
			briefing.ReasonMissing,
			"LZZ1 METAR (could not be checked: the weather service gave no usable answer, "+
				"use the official briefing)",
		))
		for _, station := range env.progress(t, job.ID).Stations {
			assert.Equal(t, briefing.StationStatusFailed, station.Status, station.ICAO)
		}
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
		var jobID atomic.Value
		env.fetcher.setHook(func(ctx context.Context) error {
			// a panic ends the progress of the attempt, so the other stations have to be reported before
			isPending := func(s briefing.StationProgress) bool {
				return s.ICAO != "LZZ1" && s.Status == briefing.StationStatusPending
			}
			for ctx.Err() == nil {
				progress, err := env.loadProgress(ctx, jobID.Load().(uuid.UUID))
				if err == nil && !slices.ContainsFunc(progress.Stations, isPending) {
					break
				}
				time.Sleep(jobPoll)
			}
			panic("always")
		})
		flightID := env.flight(t, "LZZ1", nil)
		job := env.enqueue(t, env.worker(idleConfig()), flightID)
		jobID.Store(job.ID)
		env.start(t, idleConfig())

		done := env.awaitState(t, job.ID, briefing.JobStateFailed)
		assert.Equal(t, int32(3), done.Attempt)
		assert.Equal(t, briefing.JobErrorInternal, *done.ErrorCode)
		assert.Zero(t, env.snapshots(t, flightID))
		// the panicking station is never reported: each attempt writes before the fetches and per other station
		perAttempt := 2 + len(env.progress(t, job.ID).Stations)
		assert.Equal(t, int64(1+3*perAttempt), env.sequence(t, flightID),
			"enqueue, then claim, progress and end of three attempts")
	})

	t.Run("an overdue job expires instead of a retry", func(t *testing.T) {
		env := newJobEnv(t)
		var jobID atomic.Value
		env.fetcher.setHook(func(context.Context) error {
			// this runs in the worker, which may not end the test
			_, err := env.owner.Exec(context.Background(),
				`UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, jobID.Load())
			assert.NoError(t, err) //nolint:testifylint // require may not end the test from here
			panic("after the limit")
		})
		worker := env.worker(idleConfig())
		job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
		jobID.Store(job.ID)
		running := env.start(t, idleConfig())

		done := env.awaitState(t, job.ID, briefing.JobStateExpired)
		assert.Nil(t, done.ErrorCode)
		assert.NotEmpty(t, env.progress(t, job.ID).Stations)
		eventually(t, func(t testingT) bool {
			return running.metric(t, "briefing_job_outcomes_total",
				map[string]string{"outcome": briefing.JobStateExpired}) == 1
		})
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
			stations := len(env.awaitHeldTarget(t, job.ID).Stations)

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
			assert.Equal(t, int64(3+stations), env.sequence(t, flightID), "enqueue, claim, progress and release")
			assert.Zero(t, env.snapshots(t, flightID))
		})
	}
}

func TestJobWorker_WaitsForTheSchema(t *testing.T) {
	env := newJobEnv(t)
	required, err := db.RequiredSchemaVersion()
	require.NoError(t, err)
	worker := env.worker(idleConfig())
	job := env.enqueue(t, worker, env.flight(t, "LZZ1", nil))
	env.exec(t, `UPDATE public.goose_db_version SET is_applied = false WHERE version_id = $1`, required)
	warnings := func() int { return strings.Count(env.logs.String(), "waiting for the database schema") }

	startWorker(t, worker)

	assert.Never(t, func() bool { return env.job(t, job.ID).State != briefing.JobStateQueued }, time.Second, jobPoll)
	assert.Equal(t, 1, warnings(), "an unchanged error is logged once")
	// another error text
	env.exec(t, `UPDATE public.goose_db_version SET is_applied = false WHERE version_id = $1`, required-1)
	eventually(t, func(testingT) bool { return warnings() == 2 })

	// another kind of error waits for the interval since the last warning
	env.exec(t, `REVOKE SELECT ON public.goose_db_version FROM flight_briefing_app`)
	assert.Never(t, func() bool { return warnings() > 2 }, time.Second, jobPoll)
	env.clock.Set(env.clock.Now().Add(29 * time.Second))
	assert.Never(t, func() bool { return warnings() > 2 }, time.Second, jobPoll)
	env.clock.Set(env.clock.Now().Add(time.Second))
	eventually(t, func(testingT) bool { return warnings() == 3 })
	// an outdated schema does not wait
	env.exec(t, `GRANT SELECT ON public.goose_db_version TO flight_briefing_app`)
	eventually(t, func(testingT) bool { return warnings() == 4 })
	assert.NotContains(t, env.logs.String(), "database schema ready")
	env.exec(t, `UPDATE public.goose_db_version SET is_applied = true WHERE version_id >= $1`, required-1)
	eventually(t, func(c testingT) bool { return env.job(c, job.ID).State == briefing.JobStateSucceeded })
	assert.Equal(t, 1, strings.Count(env.logs.String(), "database schema ready"))
}

func TestJobWorker_StoppedBeforeTheSchemaWasReady(t *testing.T) {
	t.Parallel()

	pool, err := db.OpenPool(context.Background(), "postgres://app@127.0.0.1:1/flight_briefing_test?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	logs := &syncBuffer{}
	service := briefing.NewService(pool, loadTestRules(t), &jobFetcher{}, nil, "test", logging.New(logs))
	worker := briefing.NewJobWorker(service, idleConfig(), briefing.NewJobMetrics(prometheus.NewRegistry()))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	worker.Run(ctx)

	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	assert.Equal(t, 1, strings.Count(logs.String(), "waiting for the database schema"))
	assert.NotContains(t, logs.String(), "failed to release briefing jobs")
}

func TestJobWorker_SweepRaisesTheSequence(t *testing.T) {
	env := newJobEnv(t)
	flightID := env.flight(t, "LZZ1", nil)
	job := env.enqueue(t, env.worker(idleConfig()), flightID)
	before := env.sequence(t, flightID)
	env.exec(t, `UPDATE app.briefing_job SET expires_at = clock_timestamp() WHERE id = $1`, job.ID)
	cfg := idleConfig()
	cfg.SweepInterval = 10 * time.Millisecond
	env.start(t, cfg)

	env.awaitState(t, job.ID, briefing.JobStateExpired)
	assert.Equal(t, before+1, env.sequence(t, flightID))
}

func TestJobWorker_SweepFailsTheLastAttempt(t *testing.T) {
	env := newJobEnv(t)
	held := env.fetcher.holdFirst()
	cfg := idleConfig()
	cfg.MaxAttempts = 1
	dead := env.start(t, cfg)
	flightID := env.flight(t, "LZZ1", nil)
	job := env.enqueue(t, dead, flightID)
	await(t, held.entered)
	env.awaitHeldTarget(t, job.ID)
	before := env.sequence(t, flightID)
	env.exec(t, `UPDATE app.briefing_job SET lease_until = clock_timestamp() WHERE id = $1`, job.ID)

	cfg.SweepInterval = 10 * time.Millisecond
	other := env.start(t, cfg)
	failed := env.awaitState(t, job.ID, briefing.JobStateFailed)

	require.NotNil(t, failed.ErrorCode)
	assert.Equal(t, briefing.JobErrorLeaseExpired, *failed.ErrorCode)
	assert.Equal(t, before+1, env.sequence(t, flightID))
	eventually(t, func(t testingT) bool {
		return other.metric(t, "briefing_job_outcomes_total",
			map[string]string{"outcome": briefing.JobStateFailed}) == 1
	})
	assert.Zero(t, env.snapshots(t, flightID))
}

func TestJobWorker_CleanupKeepsTheLastFailure(t *testing.T) {
	ctx := context.Background()
	env := newJobEnv(t)
	idle := env.worker(idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	end := func(set string) uuid.UUID {
		t.Helper()
		job := env.enqueue(t, idle, flightID)
		env.exec(t, `UPDATE app.briefing_job SET `+set+`, finished_at = clock_timestamp(),
			retain_until = clock_timestamp() WHERE id = $1`, job.ID)
		return job.ID
	}
	remaining := func(t testingT, ids ...uuid.UUID) int64 {
		return env.count(t, `SELECT count(*) FROM app.briefing_job WHERE id = ANY($1)`, ids)
	}
	cfg := idleConfig()
	cfg.SweepInterval = 10 * time.Millisecond

	older := end(`state = 'expired'`)
	failed := end(`state = 'failed', error_code = 'internal_error'`)
	canceled := end(`state = 'canceled', cancel_reason = 'user'`)
	worker := env.start(t, cfg)
	eventually(t, func(t testingT) bool { return remaining(t, older, canceled) == 0 })
	worker.stop()
	assert.Equal(t, int64(1), remaining(t, failed))

	status, err := env.service.GetBriefingStatus(ctx, env.userID, flightID)
	require.NoError(t, err)
	require.NotNil(t, status.Job)
	assert.Equal(t, failed, status.Job.ID)

	end(`state = 'succeeded'`)
	env.start(t, cfg)
	eventually(t, func(t testingT) bool { return remaining(t, failed) == 0 })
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

	eventually(t, func(t testingT) bool {
		return env.count(t, `SELECT count(*) FROM app.briefing_job WHERE id = $1`, old.ID) == 0 &&
			worker.metric(t, "briefing_job_queue_depth", nil) == 1 &&
			worker.metric(t, "briefing_job_oldest_queued_age_seconds", nil) > 0
	})
	assert.Equal(t, briefing.JobStateCanceled, env.job(t, kept.ID).State)
	assert.Equal(t, briefing.JobStateQueued, env.job(t, waiting.ID).State)
}

func TestJobWorker_DeletesExpiredSessions(t *testing.T) {
	env := newJobEnv(t)
	add := func(name, expiresIn string, count int, isRevoked bool) {
		env.exec(t, `
			INSERT INTO app.session (id, user_id, token_hash, csrf_token, expires_at, hard_expires_at, revoked_at)
			SELECT uuidv7(), $1, $2 || n, 'csrf', now() + $3::text::interval, now() + interval '30 days',
				CASE WHEN $5 THEN now() END
			FROM generate_series(1, $4::integer) n`, env.userID, name, expiresIn, count, isRevoked)
	}
	remaining := func(t testingT, name string) int64 {
		return env.count(t, `SELECT count(*) FROM app.session WHERE starts_with(token_hash, $1)`, name)
	}
	// more than one batch
	add("expired-", "-1 second", 150, false)
	add("signed-out-expired-", "-1 second", 1, true)
	add("signed-out-", "1 hour", 1, true)
	add("active-", "1 hour", 1, false)

	env.start(t, idleConfig())

	eventually(t, func(t testingT) bool {
		return remaining(t, "expired-") == 0 && remaining(t, "signed-out-expired-") == 0
	})
	assert.Equal(t, int64(1), remaining(t, "signed-out-"))
	assert.Equal(t, int64(1), remaining(t, "active-"))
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
	blockedBy := func(t testingT, pid int32) int32 {
		var blocked int32
		require.NoError(t, env.owner.QueryRow(ctx, `SELECT COALESCE(min(pid), 0) FROM pg_stat_activity
			WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&blocked))
		return blocked
	}

	release()
	var finalPID int32
	eventually(t, func(t testingT) bool {
		finalPID = blockedBy(t, blockerPID)
		return finalPID != 0
	})
	go remove(flightID)
	eventually(t, func(t testingT) bool { return blockedBy(t, finalPID) != 0 })
	require.NoError(t, blocker.Rollback(ctx))
	awaitDeletion()

	eventually(t, func(t testingT) bool {
		return worker.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": "discarded"})+
			worker.metric(t, "briefing_job_outcomes_total", map[string]string{"outcome": "succeeded"}) == rounds+1
	})
	worker.stop()
	assert.Zero(t, env.count(t, `SELECT (SELECT count(*) FROM app.briefing_job) +
		(SELECT count(*) FROM app.briefing_snapshot) + (SELECT count(*) FROM app.flight_briefing_sequence)`))
	assert.NotContains(t, env.logs.String(), `"level":"ERROR"`)
	assert.NotContains(t, env.logs.String(), "deadlock")
}

// panicOnce panics after the first fetch of the target station, so that its run is retried.
type panicOnce struct {
	briefing.WeatherFetcher

	done atomic.Bool
}

func (f *panicOnce) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	results, errs := f.WeatherFetcher.FetchBatch(ctx, reqs)
	if reqs[0].StationICAO == "LZZ1" && f.done.CompareAndSwap(false, true) {
		panic("first attempt")
	}
	return results, errs
}

type upstreamFunc func(req *http.Request) string

func (f upstreamFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(f(req))),
		Request:    req,
	}, nil
}

func TestJobWorker_RetryAndRefreshUseCachedWeather(t *testing.T) {
	env := newJobEnv(t)

	var mu sync.Mutex
	hits := map[string]int{}
	upstream := upstreamFunc(func(req *http.Request) string {
		station := req.URL.Query().Get("ids")
		mu.Lock()
		defer mu.Unlock()
		hits[req.URL.Path+":"+station]++
		if strings.HasSuffix(req.URL.Path, "/taf") {
			return fmt.Sprintf("TAF %s 260800Z 2609/2618 27007KT 9999 SCT045", station)
		}
		return fmt.Sprintf("METAR %s 260900Z 27006KT 9999 FEW045 04/M02 Q1022", station)
	})
	client := weather.NewAWCClient(weather.AWCConfig{
		HTTPClient: &http.Client{Transport: upstream},
		Now:        env.clock.Now,
	}, nil)
	env.service = briefing.NewService(
		env.app, loadTestRules(t), &panicOnce{WeatherFetcher: client}, nil, "test", logging.New(env.logs),
	).WithClock(env.clock.Now)

	worker := env.start(t, idleConfig())
	flightID := env.flight(t, "LZZ1", nil)
	created := env.enqueue(t, worker, flightID)
	assert.Equal(t, int32(2), env.awaitState(t, created.ID, briefing.JobStateSucceeded).Attempt)

	refresh, _, err := worker.EnqueueJob(context.Background(), env.userID, flightID, briefing.TriggerRefresh)
	require.NoError(t, err)
	env.awaitState(t, refresh.ID, briefing.JobStateSucceeded)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, hits)
	for report, count := range hits {
		assert.Equal(t, 1, count, report)
	}
}
