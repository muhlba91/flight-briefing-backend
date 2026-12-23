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

// JobConfig holds the settings of a JobWorker. All values must be positive.
type JobConfig struct {
	// Workers is the number of jobs run at the same time.
	Workers int
	// PollInterval is the wait before an idle runner looks for a queued job again.
	PollInterval time.Duration
	// LeaseTTL is how long a claim holds without renewal. It must exceed RenewInterval plus JobFinalizeTimeout.
	LeaseTTL time.Duration
	// RenewInterval is the time between lease renewals of a running job.
	RenewInterval time.Duration
	// SweepInterval is the time between sweeps of stale jobs, cleanups and queue measurements.
	SweepInterval time.Duration
	// MaxAttempts is the number of claims after which a job fails.
	MaxAttempts int32
	// MaxAge is the time from enqueue after which a job expires.
	MaxAge time.Duration
	// Retention is how long a finished job is kept.
	Retention time.Duration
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

// EnqueueJob queues a briefing job for a flight. When the flight already has a queued or running job,
// that job is returned instead and the second result is true. An active job past its expiry is expired first.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
// trigger: Snapshot trigger of the job. Allowed are TriggerCreate, TriggerRefresh and TriggerEdit.
func (w *JobWorker) EnqueueJob(
	ctx context.Context,
	userID, flightID uuid.UUID,
	trigger string,
) (sqlc.AppBriefingJob, bool, error) {
	var job sqlc.AppBriefingJob
	var sequence int64
	var existing bool
	var expired int64
	err := w.withTx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := lockFlightForUpdate(txCtx, q, userID, flightID); err != nil {
			return err
		}
		var err error
		expired, err = q.ExpireOverdueBriefingJob(txCtx, sqlc.ExpireOverdueBriefingJobParams{
			RetentionSeconds: w.cfg.Retention.Seconds(),
			FlightID:         flightID,
			UserID:           userID,
		})
		if err != nil {
			return fmt.Errorf("failed to expire overdue briefing job: %w", err)
		}
		job, existing, err = w.insertJob(txCtx, q, userID, flightID, trigger)
		if err != nil || existing {
			return err
		}
		sequence, err = q.UpsertFlightBriefingSequence(txCtx, flightID)
		if err != nil {
			return fmt.Errorf("failed to raise briefing sequence: %w", err)
		}
		return nil
	})
	if err != nil {
		return sqlc.AppBriefingJob{}, false, err
	}
	if expired > 0 {
		w.metrics.recordOutcome(JobStateExpired, "")
	}
	if !existing {
		w.Publish(flightID, sequence)
	}
	return job, existing, nil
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

// CancelJob cancels a queued or running job and stops a run of it in this process.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Flight UUID of the job.
// jobID: Job UUID, so that a late request cannot cancel a newer job.
func (w *JobWorker) CancelJob(ctx context.Context, userID, flightID, jobID uuid.UUID) error {
	var sequence int64
	err := w.withTx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.CancelBriefingJobByUser(txCtx, sqlc.CancelBriefingJobByUserParams{
			RetentionSeconds: w.cfg.Retention.Seconds(),
			ID:               jobID,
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

	w.mu.Lock()
	for key, cancel := range w.runs {
		if key.jobID == jobID {
			cancel()
		}
	}
	w.mu.Unlock()

	w.metrics.recordOutcome(JobStateCanceled, "")
	w.Publish(flightID, sequence)
	return nil
}

// Publish announces a new briefing sequence of a flight after it was committed. It does nothing until
// status updates are pushed to clients.
// flightID: Flight UUID whose job or snapshots changed.
// sequence: New value of the flight's briefing sequence.
func (w *JobWorker) Publish(_ uuid.UUID, _ int64) {}

// withTx runs fn in a transaction which ends after the limit on both sides. The database limit also covers a
// paused process or a lost node, which would otherwise keep the flight lock or commit late.
func (w *JobWorker) withTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, w.txLimit)
	defer cancel()

	return db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		limit := fmt.Sprintf("SET LOCAL transaction_timeout = %d", w.txLimit.Milliseconds())
		if _, err := tx.Exec(txCtx, limit); err != nil {
			return fmt.Errorf("failed to limit the transaction: %w", err)
		}
		return fn(txCtx, tx)
	})
}

// raiseSequence only updates: inserting the row would lock the flight after the job and deadlock with its deletion.
func raiseSequence(ctx context.Context, q *sqlc.Queries, flightID uuid.UUID) (int64, error) {
	sequence, err := q.RaiseFlightBriefingSequence(ctx, flightID)
	if err != nil {
		return 0, fmt.Errorf("failed to raise briefing sequence: %w", err)
	}
	return sequence, nil
}
