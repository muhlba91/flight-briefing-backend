package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	runWait = 10 * time.Second
	runPoll = 5 * time.Millisecond
)

// runJobConfig gives every job a single attempt and no refresh cooldown.
func runJobConfig() briefing.JobConfig {
	return briefing.JobConfig{
		Workers:          1,
		PollInterval:     runPoll,
		LeaseTTL:         time.Hour,
		RenewInterval:    time.Hour,
		SweepInterval:    time.Hour,
		MaxAttempts:      1,
		MaxAge:           time.Hour,
		Retention:        time.Hour,
		MaxQueuedPerUser: 5,
		MaxQueued:        50,
	}
}

// startJobs runs worker until the end of the test.
func startJobs(t *testing.T, worker *briefing.JobWorker) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	var group sync.WaitGroup
	group.Go(func() { worker.Run(ctx) })
	t.Cleanup(func() {
		cancel()
		group.Wait()
	})
}

// withJobs wires h to a running worker of svc.
func withJobs(t *testing.T, h api.Handler, svc *briefing.Service) api.Handler {
	t.Helper()

	worker := briefing.NewJobWorker(svc, runJobConfig(), nil)
	startJobs(t, worker)
	return h.WithBriefingService(svc).WithJobWorker(worker)
}

func briefingStatus(ctx context.Context, t testingT, h api.Handler, flightID uuid.UUID) api.BriefingStatus {
	t.Helper()

	resp, err := h.GetBriefingStatus(ctx, api.GetBriefingStatusRequestObject{Id: flightID})
	require.NoError(t, err)
	ok, isOK := resp.(api.GetBriefingStatus200JSONResponse)
	require.True(t, isOK, "unexpected status response %T", resp)
	return ok.Body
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
	}, runWait, runPoll, msgAndArgs...)
}

// awaitRun waits until the newest job of the flight ended and returns it.
func awaitRun(ctx context.Context, t *testing.T, h api.Handler, flightID uuid.UUID) api.BriefingJob {
	t.Helper()

	var job api.BriefingJob
	eventually(t, func(t testingT) bool {
		status := briefingStatus(ctx, t, h, flightID)
		require.NotNil(t, status.BriefingJob)
		job = *status.BriefingJob
		return job.State != api.BriefingJobStateQueued && job.State != api.BriefingJobStateRunning
	})
	return job
}

func getFlight(ctx context.Context, t *testing.T, h api.Handler, flightID uuid.UUID) api.FlightDetail {
	t.Helper()

	resp, err := h.GetFlight(ctx, api.GetFlightRequestObject{Id: flightID})
	require.NoError(t, err)
	ok, isOK := resp.(api.GetFlight200JSONResponse)
	require.True(t, isOK, "unexpected flight response %T", resp)
	return api.FlightDetail(ok)
}

// queueCreate creates a flight and requires the accepted answer, without waiting for the run.
func queueCreate(ctx context.Context, t *testing.T, h api.Handler, body api.CreateFlightRequest) api.FlightDetail {
	t.Helper()

	resp, err := h.CreateFlight(ctx, api.CreateFlightRequestObject{Body: &body})
	require.NoError(t, err)
	accepted, ok := resp.(api.CreateFlight202JSONResponse)
	require.True(t, ok, "expected 202 create, got %T", resp)
	assert.False(t, accepted.AlreadyRunning)
	assert.Nil(t, accepted.Flight.LatestSnapshot)
	assert.False(t, accepted.Flight.Refreshing)
	require.NotNil(t, accepted.Flight.BriefingJob)
	return accepted.Flight
}

func queueRefresh(ctx context.Context, t *testing.T, h api.Handler, flightID uuid.UUID) api.BriefingRunAccepted {
	t.Helper()

	resp, err := h.RefreshFlight(ctx, api.RefreshFlightRequestObject{Id: flightID})
	require.NoError(t, err)
	accepted, ok := resp.(api.RefreshFlight202JSONResponse)
	require.True(t, ok, "expected 202 refresh, got %T", resp)
	return api.BriefingRunAccepted(accepted)
}

// createFlight creates a flight and returns it after its run wrote a snapshot.
func createFlight(ctx context.Context, t *testing.T, h api.Handler, body api.CreateFlightRequest) api.FlightDetail {
	t.Helper()

	flight := queueCreate(ctx, t, h, body)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(ctx, t, h, flight.Id).State)
	return getFlight(ctx, t, h, flight.Id)
}

// refreshFlight refreshes a flight and returns it after the run wrote a snapshot.
func refreshFlight(ctx context.Context, t *testing.T, h api.Handler, flightID uuid.UUID) api.FlightDetail {
	t.Helper()

	assert.False(t, queueRefresh(ctx, t, h, flightID).AlreadyRunning)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(ctx, t, h, flightID).State)
	return getFlight(ctx, t, h, flightID)
}

// assertRejectedRun requires a run which failed on changed inputs and left the snapshot of the flight as it was.
func assertRejectedRun(
	ctx context.Context,
	t *testing.T,
	h api.Handler,
	flightID uuid.UUID,
	snapshotID *uuid.UUID,
) {
	t.Helper()

	job := awaitRun(ctx, t, h, flightID)
	assert.Equal(t, api.BriefingJobStateFailed, job.State)
	require.NotNil(t, job.ErrorCode)
	assert.Equal(t, api.BriefingJobErrorCodeInputsChanged, *job.ErrorCode)
	flight := getFlight(ctx, t, h, flightID)
	if snapshotID == nil {
		assert.Nil(t, flight.LatestSnapshot)
		return
	}
	require.NotNil(t, flight.LatestSnapshot)
	assert.Equal(t, *snapshotID, flight.LatestSnapshot.Id)
}

// heldWeatherFetcher holds the fetch of LZZ1 until release is closed.
type heldWeatherFetcher struct {
	*stubWeatherFetcher

	release chan struct{}
}

func (f heldWeatherFetcher) FetchBatch(
	ctx context.Context,
	reqs []weather.FetchRequest,
) ([]weather.FetchResult, []error) {
	if reqs[0].StationICAO == "LZZ1" {
		select {
		case <-f.release:
		case <-ctx.Done():
		}
	}
	return f.stubWeatherFetcher.FetchBatch(ctx, reqs)
}

// jobsEnv is a handler whose worker does not run until the test starts it.
type jobsEnv struct {
	h       api.Handler
	worker  *briefing.JobWorker
	pool    *pgxpool.Pool
	ctx     context.Context
	foreign context.Context
	release chan struct{}
	fetcher *stubWeatherFetcher
	etd     time.Time
	logger  *slog.Logger
}

func newJobsEnv(t *testing.T, configure func(*briefing.JobConfig)) jobsEnv {
	t.Helper()

	return newLoggedJobsEnv(t, configure, logging.New(io.Discard))
}

// newLoggedJobsEnv is newJobsEnv with a logger for the handler, the service and the servers of signIn.
func newLoggedJobsEnv(t *testing.T, configure func(*briefing.JobConfig), logger *slog.Logger) jobsEnv {
	t.Helper()

	pool := openIntegrationPools(t)
	store := auth.NewPGStore(pool)
	session := func(sub string) context.Context {
		user, err := store.UpsertUserAndBootstrap(context.Background(), sub, sub+"@example.test")
		require.NoError(t, err)
		return auth.WithSession(context.Background(), auth.Session{
			ID: uuid.Must(uuid.NewV7()), UserID: user.ID, OIDCSub: user.OIDCSub, Email: user.Email,
		})
	}
	now := time.Date(2026, time.December, 26, 9, 15, 0, 0, time.UTC)
	release := make(chan struct{})
	fetcher := newSampleFlightFetcher(now)
	loadedRules, err := rules.Load()
	require.NoError(t, err)
	svc := briefing.NewService(
		pool, loadedRules, heldWeatherFetcher{fetcher, release}, nil, "test",
		logger,
	).WithClock(func() time.Time { return now })
	cfg := runJobConfig()
	cfg.RefreshCooldown = time.Minute
	if configure != nil {
		configure(&cfg)
	}
	worker := briefing.NewJobWorker(svc, cfg, nil)
	return jobsEnv{
		h: api.NewHandler(pool, logger).
			WithClock(func() time.Time { return now }).
			WithBriefingService(svc).
			WithJobWorker(worker),
		worker:  worker,
		pool:    pool,
		ctx:     session("sub-jobs-a"),
		foreign: session("sub-jobs-b"),
		release: release,
		fetcher: fetcher,
		etd:     now.Add(45 * time.Minute),
		logger:  logger,
	}
}

func (e jobsEnv) create(t *testing.T) api.FlightDetail {
	t.Helper()

	return queueCreate(e.ctx, t, e.h, api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: e.etd})
}

// poll requests the status with an If-None-Match value and reports whether the answer was 304, with its ETag.
func (e jobsEnv) poll(t *testing.T, flightID uuid.UUID, ifNoneMatch string) (bool, string) {
	t.Helper()

	request := api.GetBriefingStatusRequestObject{Id: flightID}
	if ifNoneMatch != "" {
		request.Params.IfNoneMatch = &ifNoneMatch
	}
	resp, err := e.h.GetBriefingStatus(e.ctx, request)
	require.NoError(t, err)
	switch ok := resp.(type) {
	case api.GetBriefingStatus200JSONResponse:
		assert.Equal(t, "private, no-cache", ok.Headers.CacheControl)
		return false, ok.Headers.ETag
	case api.GetBriefingStatus304Response:
		assert.Equal(t, "private, no-cache", ok.Headers.CacheControl)
		return true, ok.Headers.ETag
	default:
		require.FailNow(t, "unexpected status response", "%T", resp)
		return false, ""
	}
}

// requireChanged requires a new ETag after a change and 304 for that one.
func (e jobsEnv) requireChanged(t *testing.T, flightID uuid.UUID, previous string) string {
	t.Helper()

	unchanged, etag := e.poll(t, flightID, previous)
	require.False(t, unchanged)
	require.NotEqual(t, previous, etag)
	unchanged, again := e.poll(t, flightID, etag)
	require.True(t, unchanged)
	require.Equal(t, etag, again)
	return etag
}

func (e jobsEnv) cancelJob(t *testing.T, flightID, jobID uuid.UUID) api.BriefingStatus {
	t.Helper()

	resp, err := e.h.CancelBriefingJob(e.ctx, api.CancelBriefingJobRequestObject{Id: flightID, JobId: jobID})
	require.NoError(t, err)
	ok, isOK := resp.(api.CancelBriefingJob200JSONResponse)
	require.True(t, isOK, "unexpected cancel response %T", resp)
	return api.BriefingStatus(ok)
}

func (e jobsEnv) requireCancelNotFound(ctx context.Context, t *testing.T, flightID, jobID uuid.UUID) {
	t.Helper()

	resp, err := e.h.CancelBriefingJob(ctx, api.CancelBriefingJobRequestObject{Id: flightID, JobId: jobID})
	require.NoError(t, err)
	assert.IsType(t, api.CancelBriefingJob404JSONResponse{}, resp)
}

func TestFlights_BriefingStatusFollowsEveryChange(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)

	etag := e.requireChanged(t, flight.Id, `"0"`)
	for _, header := range []string{"W/" + etag, `"99", ` + etag, "*"} {
		unchanged, _ := e.poll(t, flight.Id, header)
		assert.True(t, unchanged, header)
	}
	for _, header := range []string{"W/*", `"99", *`} {
		unchanged, _ := e.poll(t, flight.Id, header)
		assert.False(t, unchanged, header)
	}

	startJobs(t, e.worker)
	var status api.BriefingStatus
	eventually(t, func(t testingT) bool {
		status = briefingStatus(e.ctx, t, e.h, flight.Id)
		pending := 0
		for _, station := range status.BriefingJob.Progress.Stations {
			if station.Status == api.BriefingStationStatusPending {
				pending++
			}
		}
		return pending == 1
	}, "claim and progress writes")
	assert.Equal(t, api.BriefingJobStateRunning, status.BriefingJob.State)
	assert.Equal(t, api.BriefingJobStageFetching, status.BriefingJob.Progress.Stage)
	assert.Nil(t, status.LatestSnapshotId)
	running := e.requireChanged(t, flight.Id, etag)

	body, err := json.Marshal(status)
	require.NoError(t, err)
	for _, forbidden := range []string{
		"GREEN", "AMBER", "RED", "PURPLE", "rating", "direction", "METAR ", "TAF ", "claimed_by", "attempt", "lease",
	} {
		assert.NotContains(t, string(body), forbidden)
	}

	close(e.release)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	e.requireChanged(t, flight.Id, running)
	status = briefingStatus(e.ctx, t, e.h, flight.Id)
	require.NotNil(t, status.LatestSnapshotId)
	assert.Equal(t, getFlight(e.ctx, t, e.h, flight.Id).LatestSnapshot.Id, *status.LatestSnapshotId)
	assert.False(t, status.Refreshing)

	// a refresh right after the successful run waits for the cooldown
	resp, err := e.h.RefreshFlight(e.ctx, api.RefreshFlightRequestObject{Id: flight.Id})
	require.NoError(t, err)
	cooling, ok := resp.(api.RefreshFlight429JSONResponse)
	require.True(t, ok, "expected 429, got %T", resp)
	assert.Equal(t, api.ErrorCodeRefreshCooldown, *cooling.Body.Code)
	assert.Greater(t, cooling.Headers.RetryAfter, 50)
	assert.LessOrEqual(t, cooling.Headers.RetryAfter, 60)
}

func TestFlights_CancelBriefingJob(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)
	other := e.create(t)
	first := flight.BriefingJob.Id

	e.requireCancelNotFound(e.foreign, t, flight.Id, first)
	e.requireCancelNotFound(e.ctx, t, flight.Id, other.BriefingJob.Id)
	e.requireCancelNotFound(e.ctx, t, flight.Id, uuid.Must(uuid.NewV7()))
	assert.Equal(t, api.BriefingJobStateQueued, briefingStatus(e.ctx, t, e.h, flight.Id).BriefingJob.State)

	_, queued := e.poll(t, flight.Id, "")
	status := e.cancelJob(t, flight.Id, first)
	assert.Equal(t, api.BriefingJobStateCanceled, status.BriefingJob.State)
	assert.False(t, status.Refreshing)
	canceled := e.requireChanged(t, flight.Id, queued)

	// a late click changes nothing
	row := func() string {
		var value string
		require.NoError(t, e.pool.QueryRow(context.Background(),
			`SELECT row(state, cancel_reason, finished_at)::text FROM app.briefing_job WHERE id = $1`, first,
		).Scan(&value))
		return value
	}
	before := row()
	status = e.cancelJob(t, flight.Id, first)
	assert.Equal(t, api.BriefingJobStateCanceled, status.BriefingJob.State)
	assert.Equal(t, before, row())
	unchanged, _ := e.poll(t, flight.Id, canceled)
	assert.True(t, unchanged)

	// canceling an older job leaves the newer one alone
	second := queueRefresh(e.ctx, t, e.h, flight.Id)
	require.False(t, second.AlreadyRunning)
	status = e.cancelJob(t, flight.Id, first)
	assert.Equal(t, second.Flight.BriefingJob.Id, status.BriefingJob.Id)
	assert.Equal(t, api.BriefingJobStateQueued, status.BriefingJob.State)

	close(e.release)
	startJobs(t, e.worker)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	_, succeeded := e.poll(t, flight.Id, "")
	status = e.cancelJob(t, flight.Id, second.Flight.BriefingJob.Id)
	assert.Equal(t, api.BriefingJobStateSucceeded, status.BriefingJob.State)
	assert.NotNil(t, status.LatestSnapshotId)
	unchanged, _ = e.poll(t, flight.Id, succeeded)
	assert.True(t, unchanged)
}

func TestFlights_QueueFullAndMarkWithoutSnapshot(t *testing.T) {
	e := newJobsEnv(t, func(cfg *briefing.JobConfig) { cfg.MaxQueuedPerUser = 1 })
	flight := e.create(t)

	resp, err := e.h.CreateFlight(e.ctx, api.CreateFlightRequestObject{
		Body: &api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: e.etd},
	})
	require.NoError(t, err)
	full, ok := resp.(api.CreateFlight503JSONResponse)
	require.True(t, ok, "expected 503, got %T", resp)
	assert.Equal(t, api.ErrorCodeBriefingQueueFull, *full.Body.Code)
	require.NotNil(t, full.Headers.RetryAfter)
	assert.Equal(t, 10, *full.Headers.RetryAfter)
	listResp, err := e.h.ListFlights(e.ctx, api.ListFlightsRequestObject{})
	require.NoError(t, err)
	list, ok := listResp.(api.ListFlights200JSONResponse)
	require.True(t, ok)
	require.Len(t, list.Items, 1)
	require.NotNil(t, list.Items[0].BriefingJob)
	assert.Equal(t, flight.BriefingJob.Id, list.Items[0].BriefingJob.Id)
	assert.False(t, list.Items[0].Refreshing)

	again := queueRefresh(e.ctx, t, e.h, flight.Id)
	assert.True(t, again.AlreadyRunning, "the active job wins over the full queue")

	unknownID := uuid.Must(uuid.NewV7())
	for _, snapshotID := range []*uuid.UUID{nil, &unknownID} {
		markResp, markErr := e.h.MarkFlightBriefed(e.ctx, api.MarkFlightBriefedRequestObject{
			Id:   flight.Id,
			Body: &api.MarkFlightRequest{SnapshotId: snapshotID},
		})
		require.NoError(t, markErr)
		unmarkable, isConflict := markResp.(api.MarkFlightBriefed409JSONResponse)
		require.True(t, isConflict, "expected 409, got %T", markResp)
		assert.Equal(t, api.ErrorCodeNoSnapshot, *unmarkable.Code)
	}

	e.cancelJob(t, flight.Id, flight.BriefingJob.Id)
	e.create(t)
	refreshResp, err := e.h.RefreshFlight(e.ctx, api.RefreshFlightRequestObject{Id: flight.Id})
	require.NoError(t, err)
	refused, ok := refreshResp.(api.RefreshFlight503JSONResponse)
	require.True(t, ok, "expected 503, got %T", refreshResp)
	assert.Equal(t, api.ErrorCodeBriefingQueueFull, *refused.Body.Code)
	require.NotNil(t, refused.Headers.RetryAfter)
	assert.Equal(t, 10, *refused.Headers.RetryAfter)
}

func TestFlights_BriefingRunOverHTTP(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)
	user, ok := auth.SessionFromContext(e.ctx)
	require.True(t, ok)
	const token, csrf = "session-token", "csrf-token"
	hash := sha256.Sum256([]byte(token))
	store := auth.NewPGStore(e.pool)
	_, err := store.CreateSession(e.ctx, auth.CreateSessionInput{
		UserID: user.UserID, TokenHash: hex.EncodeToString(hash[:]), CSRFToken: csrf,
		ExpiresAt: time.Now().Add(time.Hour), HardExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	logger := logging.New(io.Discard)
	config := auth.Config{AuthRateLimit: 100, AllowedSubs: []string{user.OIDCSub}}
	authService := auth.NewService(config, store, logger, nil)
	servers := transport.New(logger, e.h, transport.WithAuth(authService))

	send := func(method, path string, header map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(context.Background(), method, path, nil)
		for key, value := range header {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		return w
	}
	cookie := auth.SessionCookieName + "=" + token
	statusPath := "/api/flights/" + flight.Id.String() + "/briefing-status"
	cancelPath := "/api/flights/" + flight.Id.String() + "/briefing-jobs/" + flight.BriefingJob.Id.String() + "/cancel"

	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, statusPath, nil).Code)
	first := send(http.MethodGet, statusPath, map[string]string{"Cookie": cookie})
	require.Equal(t, http.StatusOK, first.Code)
	etag := first.Header().Get("ETag")
	assert.Equal(t, `"1"`, etag)
	unchanged := send(http.MethodGet, statusPath, map[string]string{"Cookie": cookie, "If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, unchanged.Code)
	assert.Empty(t, unchanged.Body.String())
	for _, w := range []*httptest.ResponseRecorder{first, unchanged} {
		assert.Equal(t, etag, w.Header().Get("ETag"))
		assert.Equal(t, "private, no-cache", w.Header().Get("Cache-Control"))
	}

	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, cancelPath, nil).Code)
	assert.Equal(t, http.StatusForbidden, send(http.MethodPost, cancelPath, map[string]string{"Cookie": cookie}).Code)
	canceled := send(http.MethodPost, cancelPath, map[string]string{"Cookie": cookie, auth.CSRFHeaderName: csrf})
	require.Equal(t, http.StatusOK, canceled.Code)
	var status api.BriefingStatus
	require.NoError(t, json.Unmarshal(canceled.Body.Bytes(), &status))
	assert.Equal(t, api.BriefingJobStateCanceled, status.BriefingJob.State)
}

// insertEndedJob writes a job of the flight in a final state, as the user of e.ctx.
func (e jobsEnv) insertEndedJob(t *testing.T, flightID, jobID uuid.UUID, state string, enqueuedAt time.Time) {
	t.Helper()

	user, ok := auth.SessionFromContext(e.ctx)
	require.True(t, ok)
	_, err := e.pool.Exec(context.Background(), `
		INSERT INTO app.briefing_job
			(id, flight_id, user_id, trigger, state, error_code, cancel_reason,
			 enqueued_at, finished_at, expires_at, retain_until)
		VALUES ($1, $2, $3, 'refresh', $4,
			CASE WHEN $4 = 'failed' THEN 'internal_error' END, CASE WHEN $4 = 'canceled' THEN 'user' END,
			$5, $5, $5, $5::timestamptz + interval '1 hour')`,
		jobID, flightID, user.UserID, state, enqueuedAt)
	require.NoError(t, err)
}

func (e jobsEnv) listJobs(ctx context.Context, t *testing.T, limit *int) []api.BriefingJobListItem {
	t.Helper()

	resp, err := e.h.ListBriefingJobs(ctx, api.ListBriefingJobsRequestObject{
		Params: api.ListBriefingJobsParams{Limit: limit},
	})
	require.NoError(t, err)
	ok, isOK := resp.(api.ListBriefingJobs200JSONResponse)
	require.True(t, isOK, "unexpected job list response %T", resp)
	return ok.Items
}

func listedIDs(items []api.BriefingJobListItem) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Job.Id)
	}
	return ids
}

func TestBriefingJobs_ListOrderAndLimits(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)
	e.cancelJob(t, flight.Id, flight.BriefingJob.Id)

	// ids rise against the enqueue time, and the two newest share it, so that only the id orders them
	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	want := []uuid.UUID{flight.BriefingJob.Id}
	older := make([]uuid.UUID, 201)
	for i := range older {
		older[i] = uuid.Must(uuid.NewV7())
	}
	for i, id := range older {
		e.insertEndedJob(t, flight.Id, id, "succeeded", base.Add(-time.Duration(max(i, 1))*time.Second))
	}
	want = append(want, older[1], older[0])
	want = append(want, older[2:]...)

	assert.Equal(t, want[:50], listedIDs(e.listJobs(e.ctx, t, nil)))
	for _, limit := range []int{1, 200} {
		assert.Equal(t, want[:limit], listedIDs(e.listJobs(e.ctx, t, &limit)))
	}
	for _, limit := range []int{-1, 0, 201} {
		resp, err := e.h.ListBriefingJobs(e.ctx, api.ListBriefingJobsRequestObject{
			Params: api.ListBriefingJobsParams{Limit: &limit},
		})
		require.NoError(t, err)
		rejected, ok := resp.(api.ListBriefingJobs422JSONResponse)
		require.True(t, ok, "limit %d: expected 422, got %T", limit, resp)
		require.Len(t, rejected.Messages, 1)
		assert.Equal(t, "invalid_limit", rejected.Messages[0].Code)
	}
}

func TestBriefingJobs_ListPerUserAndFlight(t *testing.T) {
	e := newJobsEnv(t, nil)
	own, deleted := e.create(t), e.create(t)
	foreign := queueCreate(e.foreign, t, e.h, api.CreateFlightRequest{TargetAerodrome: "LZZ1", EtdUtc: e.etd})
	_, err := e.pool.Exec(context.Background(),
		"UPDATE app.flight SET title = 'Christmas flight' WHERE id = $1", own.Id)
	require.NoError(t, err)

	assert.ElementsMatch(t, []uuid.UUID{own.BriefingJob.Id, deleted.BriefingJob.Id},
		listedIDs(e.listJobs(e.ctx, t, nil)))
	assert.Equal(t, []uuid.UUID{foreign.BriefingJob.Id}, listedIDs(e.listJobs(e.foreign, t, nil)))

	resp, err := e.h.DeleteFlight(e.ctx, api.DeleteFlightRequestObject{Id: deleted.Id})
	require.NoError(t, err)
	require.IsType(t, api.DeleteFlight204Response{}, resp)
	left := e.listJobs(e.ctx, t, nil)
	require.Equal(t, []uuid.UUID{own.BriefingJob.Id}, listedIDs(left))
	require.NotNil(t, left[0].Flight.Title)
	assert.Equal(t, "Christmas flight", *left[0].Flight.Title)
	assert.Len(t, e.listJobs(e.foreign, t, nil), 1)
}

func TestBriefingJobs_ListFinalStates(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)

	active := e.listJobs(e.ctx, t, nil)
	require.Len(t, active, 1)
	assert.Equal(t, api.BriefingJobStateQueued, active[0].Job.State)
	assert.Zero(t, active[0].Attempt)
	assert.Nil(t, active[0].RetainUntil)
	assert.Equal(t, api.BriefingJobFlight{
		Id: flight.Id, Title: flight.Title, TargetAerodrome: flight.TargetAerodrome, EtdUtc: e.etd,
	}, active[0].Flight)
	e.cancelJob(t, flight.Id, flight.BriefingJob.Id)

	for i, state := range []string{"succeeded", "failed", "expired"} {
		e.insertEndedJob(t, flight.Id, uuid.Must(uuid.NewV7()), state, time.Now().Add(-time.Duration(i+1)*time.Hour))
	}
	states := make([]api.BriefingJobState, 0, 4)
	for _, item := range e.listJobs(e.ctx, t, nil) {
		states = append(states, item.Job.State)
		assert.NotNil(t, item.RetainUntil, item.Job.State)
		assert.Equal(t, item.Job.State == api.BriefingJobStateFailed, item.Job.ErrorCode != nil, item.Job.State)
	}
	assert.Equal(t, []api.BriefingJobState{
		api.BriefingJobStateCanceled, api.BriefingJobStateSucceeded,
		api.BriefingJobStateFailed, api.BriefingJobStateExpired,
	}, states)
}

func TestBriefingJobs_ListOverHTTP(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)
	user, ok := auth.SessionFromContext(e.ctx)
	require.True(t, ok)
	const token = "session-token"
	hash := sha256.Sum256([]byte(token))
	store := auth.NewPGStore(e.pool)
	_, err := store.CreateSession(e.ctx, auth.CreateSessionInput{
		UserID: user.UserID, TokenHash: hex.EncodeToString(hash[:]), CSRFToken: "csrf-token",
		ExpiresAt: time.Now().Add(time.Hour), HardExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	logger := logging.New(io.Discard)
	config := auth.Config{AuthRateLimit: 100, AllowedSubs: []string{user.OIDCSub}}
	servers := transport.New(logger, e.h, transport.WithAuth(auth.NewService(config, store, logger, nil)))

	get := func(path, cookie string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		if cookie != "" {
			r.Header.Set("Cookie", auth.SessionCookieName+"="+cookie)
		}
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		return w
	}
	const path = "/api/briefing-jobs"

	assert.Equal(t, http.StatusUnauthorized, get(path, "").Code)
	assert.Equal(t, http.StatusUnauthorized, get(path, "unknown-token").Code)
	for _, limit := range []string{"0", "201"} {
		assert.Equal(t, http.StatusUnprocessableEntity, get(path+"?limit="+limit, token).Code, limit)
	}

	startJobs(t, e.worker)
	eventually(t, func(t testingT) bool {
		return briefingStatus(e.ctx, t, e.h, flight.Id).BriefingJob.State == api.BriefingJobStateRunning
	})
	var workerID string
	var leaseUntil time.Time
	require.NoError(t, e.pool.QueryRow(context.Background(), `
		UPDATE app.briefing_job SET progress = progress || '{"error": "SQLSTATE 23505"}'
		WHERE id = $1 RETURNING claimed_by, lease_until`, flight.BriefingJob.Id).Scan(&workerID, &leaseUntil))

	assertNoInternals := func() api.BriefingJobList {
		t.Helper()
		w := get(path, token)
		require.Equal(t, http.StatusOK, w.Code)
		for _, forbidden := range []string{
			"claimed_by", "lease_until", workerID, leaseUntil.UTC().Format(time.RFC3339Nano), "SQLSTATE",
			"GREEN", "AMBER", "RED", "PURPLE", "rating", "direction", "overall", "snapshot", "METAR ", "TAF ",
		} {
			assert.NotContains(t, w.Body.String(), forbidden)
		}
		var list api.BriefingJobList
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
		require.Len(t, list.Items, 1)
		return list
	}

	running := assertNoInternals().Items[0]
	assert.Equal(t, 1, running.Attempt)
	assert.Nil(t, running.RetainUntil)

	close(e.release)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	finished := assertNoInternals().Items[0]
	require.NotNil(t, finished.RetainUntil)
	require.NotNil(t, finished.Job.FinishedAt)
	assert.Equal(t, time.Hour, finished.RetainUntil.Sub(*finished.Job.FinishedAt))
}

func TestRetryAfterSeconds(t *testing.T) {
	for _, tc := range []struct {
		after time.Duration
		want  int
	}{
		{after: 0, want: 1},
		{after: 200 * time.Millisecond, want: 1},
		{after: 14 * time.Second, want: 14},
		{after: 14200 * time.Millisecond, want: 15},
	} {
		t.Run(tc.after.String(), func(t *testing.T) {
			assert.Equal(t, tc.want, api.RetryAfterSeconds(tc.after))
		})
	}
}

func TestFlights_AnswersNameTheFailedRefresh(t *testing.T) {
	e := newJobsEnv(t, nil)
	flight := e.create(t)
	close(e.release)
	startJobs(t, e.worker)
	awaitRun(e.ctx, t, e.h, flight.Id)

	requireFailure := func(want *api.RefreshFailure) {
		t.Helper()
		status := briefingStatus(e.ctx, t, e.h, flight.Id)
		detail := getFlight(e.ctx, t, e.h, flight.Id)
		resp, err := e.h.ListFlights(e.ctx, api.ListFlightsRequestObject{})
		require.NoError(t, err)
		list, ok := resp.(api.ListFlights200JSONResponse)
		require.True(t, ok, "unexpected flight list response %T", resp)
		require.Len(t, list.Items, 1)
		assert.Equal(t, want, status.RefreshFailure)
		assert.Equal(t, want, detail.RefreshFailure)
		assert.Equal(t, want, list.Items[0].RefreshFailure)
	}
	base := time.Now().UTC().Add(time.Minute).Truncate(time.Second)

	requireFailure(nil)
	e.insertEndedJob(t, flight.Id, uuid.Must(uuid.NewV7()), "failed", base)
	requireFailure(&api.RefreshFailure{FailedAt: base, ErrorCode: new(api.BriefingJobErrorCodeInternalError)})
	e.insertEndedJob(t, flight.Id, uuid.Must(uuid.NewV7()), "expired", base.Add(time.Second))
	requireFailure(&api.RefreshFailure{FailedAt: base.Add(time.Second)})
	e.insertEndedJob(t, flight.Id, uuid.Must(uuid.NewV7()), "succeeded", base.Add(2*time.Second))
	requireFailure(nil)
}
