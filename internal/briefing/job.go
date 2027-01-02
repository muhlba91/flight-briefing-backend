package briefing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
)

// JobConfig holds the settings of a JobWorker. serve requires all values to be positive.
type JobConfig struct {
	// Workers is the number of jobs run at the same time.
	Workers int
	// PollInterval is the wait before an idle runner looks for a queued job again.
	PollInterval time.Duration
	// LeaseTTL is how long a claim holds without renewal. It must exceed RenewInterval plus JobFinalizeTimeout.
	LeaseTTL time.Duration
	// RenewInterval is the time between lease renewals of a running job.
	RenewInterval time.Duration
	// SweepInterval is the time between sweeps of stale jobs, cleanups of old jobs and expired sessions, and queue
	// measurements.
	SweepInterval time.Duration
	// MaxAttempts is the number of claims after which a job fails.
	MaxAttempts int32
	// MaxAge is the time from enqueue after which a job expires.
	MaxAge time.Duration
	// Retention is how long a finished job is kept.
	Retention time.Duration
	// RefreshCooldown is the time after a successful job of a flight before a refresh may queue the next one.
	RefreshCooldown time.Duration
	// MaxQueuedPerUser is the number of queued jobs one user may have.
	MaxQueuedPerUser int
	// MaxQueued is the number of queued jobs of all users.
	MaxQueued int
}

// JobWorker queues briefing jobs and runs them in this process.
type JobWorker struct {
	service *Service
	cfg     JobConfig
	metrics *JobMetrics
	id      string
	txLimit time.Duration

	mu   sync.Mutex
	runs map[runKey]context.CancelFunc
}

type runKey struct {
	jobID   uuid.UUID
	attempt int32
}

// NewJobWorker creates a job worker with a process-unique claim identity.
// service: Briefing service whose pool, clock, fetcher and rules the runs use.
// cfg: Validated worker settings.
// metrics: Optional Prometheus metrics of the jobs.
func NewJobWorker(service *Service, cfg JobConfig, metrics *JobMetrics) *JobWorker {
	return &JobWorker{
		service: service,
		cfg:     cfg,
		metrics: metrics,
		id:      mustUUIDv7().String(),
		txLimit: JobFinalizeTimeout,
		runs:    make(map[runKey]context.CancelFunc),
	}
}

// CreateQuickCheck creates a single-aerodrome quick-check flight and queues its first briefing job. The inputs
// are validated as the job loads them, without a weather fetch. A full queue creates nothing.
// ctx: Request context.
// userID: Authenticated user UUID.
// params: Quick-check flight parameters.
func (w *JobWorker) CreateQuickCheck(
	ctx context.Context,
	userID uuid.UUID,
	params CreateQuickCheckParams,
) (FlightDetail, error) {
	s := w.service
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	if s.rules == nil {
		return FlightDetail{}, ErrNilRules
	}

	norm, err := validateCreateQuickCheckParams(params)
	if err != nil {
		return FlightDetail{}, err
	}
	if _, err = s.loadEvaluationInputs(
		ctx,
		sqlc.New(s.pool),
		s.loadSeedAerodromeBundleTx,
		userID,
		norm.TargetAerodrome,
		norm.ETDUTC,
		norm.ETDBeforeMin,
		norm.ETDAfterMin,
		norm.RegistrationID,
		false,
		true,
	); err != nil {
		return FlightDetail{}, err
	}

	var detail FlightDetail
	var sequence int64
	err = db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if limitErr := w.checkQueueLimits(txCtx, q, userID); limitErr != nil {
			return limitErr
		}
		if norm.RegistrationID != nil {
			if lockErr := lockActiveRegistrationForFlight(txCtx, q, userID, *norm.RegistrationID); lockErr != nil {
				return lockErr
			}
		}
		flight, createErr := q.CreateQuickCheckFlight(txCtx, sqlc.CreateQuickCheckFlightParams{
			ID:              mustUUIDv7(),
			UserID:          userID,
			Title:           norm.Title,
			TargetAerodrome: &norm.TargetAerodrome,
			EtdUtc:          norm.ETDUTC.UTC(),
			EtdBeforeMin:    db.ToInt32Ptr(norm.ETDBeforeMin),
			EtdAfterMin:     db.ToInt32Ptr(norm.ETDAfterMin),
			RegistrationID:  norm.RegistrationID,
			Description:     norm.Description,
		})
		if createErr != nil {
			return fmt.Errorf("failed to create flight: %w", createErr)
		}
		if _, _, sequence, createErr = w.queueJob(txCtx, q, userID, flight.ID, TriggerCreate); createErr != nil {
			return createErr
		}
		detail, createErr = loadFlightDetailInTx(txCtx, q, userID, flight, s.refreshWindow)
		return createErr
	})
	if err != nil {
		return FlightDetail{}, err
	}
	w.Publish(detail.Flight.ID, sequence)
	return detail, nil
}

// RefreshFlight queues a briefing job which re-fetches the weather of a flight. When the flight already has an
// active job, nothing is queued and the second result is true. An active job past its expiry is expired, its run
// is stopped and a new job is queued. It first stores the cruise settings of a route flight of an earlier
// version, or of one whose type lost a setting. The latter is a change of the flight, which hides the earlier
// briefings, and the answer warns with cruise_settings_replaced.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (w *JobWorker) RefreshFlight(ctx context.Context, userID, flightID uuid.UUID) (FlightDetail, bool, error) {
	if w.service.pool == nil {
		return FlightDetail{}, false, ErrNilPool
	}

	var replaced bool
	// the flight with the cruise settings which the queued run uses
	var refreshed *sqlc.AppFlight
	admit := func(txCtx context.Context, q *sqlc.Queries, flight sqlc.AppFlight) error {
		if flight.TargetAerodrome == nil && flight.RouteID == nil {
			return ErrAerodromeNotFound
		}
		seed, _, err := loadSeedInfo(txCtx, q)
		if err != nil {
			return err
		}
		if seed.ID == nil {
			return ErrNoReferenceData
		}
		if cooldownErr := w.checkRefreshCooldown(txCtx, q, userID, flightID); cooldownErr != nil {
			return cooldownErr
		}
		if err = w.checkQueueLimits(txCtx, q, userID); err != nil {
			return err
		}
		replaced, err = refreshPerfOptions(txCtx, q, &flight)
		refreshed = &flight
		return err
	}
	var detail FlightDetail
	// read under the flight lock, so that the answer shows the job as queued and not as it is a moment later
	load := func(txCtx context.Context, q *sqlc.Queries, flight sqlc.AppFlight) error {
		if refreshed != nil {
			flight = *refreshed
		}
		var err error
		detail, err = loadFlightDetailInTx(txCtx, q, userID, flight, w.service.refreshWindow)
		if replaced && err == nil && detail.Route != nil {
			warnReplaced(detail.Route, lostCruiseSettingMessage)
		}
		return err
	}
	_, existing, err := w.enqueue(ctx, userID, flightID, TriggerRefresh, admit, load)
	if err != nil {
		return FlightDetail{}, false, err
	}
	return detail, existing, nil
}

func (w *JobWorker) checkRefreshCooldown(ctx context.Context, q *sqlc.Queries, userID, flightID uuid.UUID) error {
	remaining, err := q.GetRefreshCooldownRemaining(ctx, sqlc.GetRefreshCooldownRemainingParams{
		CooldownSeconds: w.cfg.RefreshCooldown.Seconds(),
		FlightID:        flightID,
		UserID:          userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to check the refresh cooldown: %w", err)
	}
	if remaining > 0 {
		return &RetryLaterError{Err: ErrRefreshCooldown, After: time.Duration(remaining * float64(time.Second))}
	}
	return nil
}

// checkQueueLimits takes no lock: requests which count at the same time can all pass, at most one per connection
// of the pool.
func (w *JobWorker) checkQueueLimits(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) error {
	queued, err := q.CountQueuedBriefingJobs(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to count queued briefing jobs: %w", err)
	}
	if queued.UserCount >= int64(w.cfg.MaxQueuedPerUser) || queued.TotalCount >= int64(w.cfg.MaxQueued) {
		return &RetryLaterError{Err: ErrQueueFull, After: QueueRetryAfter}
	}
	return nil
}

// enqueue queues a briefing job for a flight. A queued or running job of the flight is returned instead and the
// second result is true. An active job past its expiry is expired first. An optional admit can reject a new job, and
// an optional load reads the flight in the same transaction.
func (w *JobWorker) enqueue(
	ctx context.Context,
	userID, flightID uuid.UUID,
	trigger string,
	admit, load func(ctx context.Context, q *sqlc.Queries, flight sqlc.AppFlight) error,
) (sqlc.AppBriefingJob, bool, error) {
	var job sqlc.AppBriefingJob
	var sequence int64
	var existing bool
	var expired *sqlc.AppBriefingJob
	err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		flight, err := lockFlightForUpdate(txCtx, q, userID, flightID)
		if err != nil {
			return err
		}
		if expired, err = w.expireOverdueJob(txCtx, q, userID, flightID); err != nil {
			return err
		}
		job, existing, sequence, err = w.queueUnlessActive(txCtx, q, flight, trigger, admit)
		if err != nil {
			return err
		}
		if load != nil {
			return load(txCtx, q, flight)
		}
		return nil
	})
	if err != nil {
		return sqlc.AppBriefingJob{}, false, err
	}
	if expired != nil {
		w.endCanceled(*expired)
	}
	if !existing {
		w.Publish(flightID, sequence)
	}
	return job, existing, nil
}

func (w *JobWorker) expireOverdueJob(
	ctx context.Context,
	q *sqlc.Queries,
	userID, flightID uuid.UUID,
) (*sqlc.AppBriefingJob, error) {
	job, err := q.ExpireOverdueBriefingJob(ctx, sqlc.ExpireOverdueBriefingJobParams{
		RetentionSeconds: w.cfg.Retention.Seconds(),
		FlightID:         flightID,
		UserID:           userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no overdue job is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("failed to expire overdue briefing job: %w", err)
	}
	return &job, nil
}

// queueUnlessActive returns the active job of the flight and true, or queues a new one if admit allows it.
func (w *JobWorker) queueUnlessActive(
	ctx context.Context,
	q *sqlc.Queries,
	flight sqlc.AppFlight,
	trigger string,
	admit func(ctx context.Context, q *sqlc.Queries, flight sqlc.AppFlight) error,
) (sqlc.AppBriefingJob, bool, int64, error) {
	if admit != nil {
		job, existing, err := activeJob(ctx, q, flight.UserID, flight.ID)
		if err != nil || existing {
			return job, existing, 0, err
		}
		if err = admit(ctx, q, flight); err != nil {
			return sqlc.AppBriefingJob{}, false, 0, err
		}
	}
	return w.queueJob(ctx, q, flight.UserID, flight.ID, trigger)
}

// activeJob returns the queued or running job of the flight, the second result is false when there is none.
func activeJob(
	ctx context.Context,
	q *sqlc.Queries,
	userID, flightID uuid.UUID,
) (sqlc.AppBriefingJob, bool, error) {
	job, err := q.GetActiveBriefingJobByFlightID(ctx, sqlc.GetActiveBriefingJobByFlightIDParams{
		FlightID: flightID,
		UserID:   userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.AppBriefingJob{}, false, nil
	}
	if err != nil {
		return sqlc.AppBriefingJob{}, false, fmt.Errorf("failed to load active briefing job: %w", err)
	}
	return job, true, nil
}

// queueJob inserts a job and raises the flight's sequence, which it returns. An active job stays as it is.
func (w *JobWorker) queueJob(
	ctx context.Context,
	q *sqlc.Queries,
	userID, flightID uuid.UUID,
	trigger string,
) (sqlc.AppBriefingJob, bool, int64, error) {
	job, existing, err := w.insertJob(ctx, q, userID, flightID, trigger)
	if err != nil || existing {
		return job, existing, 0, err
	}
	sequence, err := q.UpsertFlightBriefingSequence(ctx, flightID)
	if err != nil {
		return job, false, 0, fmt.Errorf("failed to raise briefing sequence: %w", err)
	}
	return job, false, sequence, nil
}

// insertJob inserts a queued job, or returns the active one of the flight and true. The caller holds the
// flight lock.
func (w *JobWorker) insertJob(
	ctx context.Context,
	q *sqlc.Queries,
	userID, flightID uuid.UUID,
	trigger string,
) (sqlc.AppBriefingJob, bool, error) {
	// a cancel or sweep can end the conflicting job before it is read, then the second insert succeeds
	for range 2 {
		job, err := q.EnqueueBriefingJob(ctx, sqlc.EnqueueBriefingJobParams{
			ID:            mustUUIDv7(),
			Trigger:       trigger,
			MaxAgeSeconds: w.cfg.MaxAge.Seconds(),
			FlightID:      flightID,
			UserID:        userID,
		})
		if err == nil {
			return job, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return sqlc.AppBriefingJob{}, false, fmt.Errorf("failed to enqueue briefing job: %w", err)
		}

		job, err = q.GetActiveBriefingJobByFlightID(ctx, sqlc.GetActiveBriefingJobByFlightIDParams{
			FlightID: flightID,
			UserID:   userID,
		})
		if err == nil {
			return job, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return sqlc.AppBriefingJob{}, false, fmt.Errorf("failed to load active briefing job: %w", err)
		}
	}
	return sqlc.AppBriefingJob{}, false, ErrConflict
}

// CancelJob cancels a queued or running job and stops a run of it in this process. An overdue job expires instead.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Flight UUID of the job.
// jobID: Job UUID, so that a late request cannot cancel a newer job.
func (w *JobWorker) CancelJob(ctx context.Context, userID, flightID, jobID uuid.UUID) error {
	if w.service.pool == nil {
		return ErrNilPool
	}

	var job sqlc.AppBriefingJob
	var sequence int64
	err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		job, err = q.CancelBriefingJob(txCtx, sqlc.CancelBriefingJobParams{
			RetentionSeconds: w.cfg.Retention.Seconds(),
			CancelReason:     CancelReasonUser,
			ID:               &jobID,
			FlightID:         flightID,
			UserID:           userID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrJobNotFound
			}
			return fmt.Errorf("failed to cancel briefing job: %w", err)
		}
		sequence, err = raiseSequence(txCtx, q, flightID)
		return err
	})
	if err != nil {
		return err
	}

	w.endCanceled(job)
	w.Publish(flightID, sequence)
	return nil
}

// endCanceled stops a run of a canceled or expired job in this process, after the change was committed.
func (w *JobWorker) endCanceled(job sqlc.AppBriefingJob) {
	w.stopRuns(func(key runKey) bool { return key.jobID == job.ID })
	w.metrics.recordOutcome(job.State, "")
}

func (w *JobWorker) stopRuns(matches func(runKey) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, cancel := range w.runs {
		if matches(key) {
			cancel()
		}
	}
}

// Publish announces a new briefing sequence of a flight after it was committed. It does nothing until
// status updates are pushed to clients.
// flightID: Flight UUID whose job or snapshots changed.
// sequence: New value of the flight's briefing sequence.
func (w *JobWorker) Publish(_ uuid.UUID, _ int64) {}

// raiseSequence only updates: inserting the row would lock the flight after the job and deadlock with its deletion.
func raiseSequence(ctx context.Context, q *sqlc.Queries, flightID uuid.UUID) (int64, error) {
	sequence, err := q.RaiseFlightBriefingSequence(ctx, flightID)
	if err != nil {
		return 0, fmt.Errorf("failed to raise briefing sequence: %w", err)
	}
	return sequence, nil
}
