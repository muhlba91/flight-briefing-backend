package briefing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

const (
	cleanupBatchSize = 100
	// schemaWarnInterval is the least time between two warnings about other errors while the schema is awaited.
	schemaWarnInterval = 30 * time.Second
)

// Run waits for the database schema, then claims and runs jobs, sweeps stale ones and deletes old ones and expired
// sessions until ctx ends. It then releases the leases of this worker and returns once none of its goroutines uses
// the pool anymore.
// ctx: Context whose end stops the worker.
func (w *JobWorker) Run(ctx context.Context) {
	// without the schema nothing was claimed, so there is nothing to release
	if !w.waitForSchema(ctx) {
		return
	}
	var group sync.WaitGroup
	for range w.cfg.Workers {
		group.Go(func() { w.claimLoop(ctx) })
	}
	group.Go(func() { w.sweepLoop(ctx) })
	// released only after the runners ended, so that none of them claims again afterwards
	group.Wait()

	releaseCtx := context.WithoutCancel(ctx)
	if err := w.release(releaseCtx); err != nil {
		w.service.logger.ErrorContext(releaseCtx, "failed to release briefing jobs",
			slog.Any(logging.KeyError, err))
	}
}

// waitForSchema tries until the schema is ready and reports false if ctx ends first. A database error never ends
// the wait, as a return of Run stops the servers.
func (w *JobWorker) waitForSchema(ctx context.Context) bool {
	var logged string
	var warned time.Time
	for ctx.Err() == nil {
		err := db.CheckSchemaReady(ctx, w.service.pool)
		if err == nil {
			if logged != "" {
				w.service.logger.InfoContext(ctx, "database schema ready")
			}
			return true
		}
		// a text which varies with every attempt must not warn every time, an outdated schema changes only with
		// a migration
		now := w.service.nowUTC()
		due := logged == "" || errors.Is(err, db.ErrSchemaNotReady) || now.Sub(warned) >= schemaWarnInterval
		if ctx.Err() == nil && err.Error() != logged && due {
			logged, warned = err.Error(), now
			w.service.logger.WarnContext(ctx, "waiting for the database schema", slog.Any(logging.KeyError, err))
		}
		select {
		case <-ctx.Done():
		case <-time.After(w.cfg.PollInterval):
		}
	}
	return false
}

func (w *JobWorker) claimLoop(ctx context.Context) {
	for ctx.Err() == nil {
		job, found, err := w.claim(ctx)
		if err != nil && ctx.Err() == nil {
			w.service.logger.ErrorContext(ctx, "failed to claim a briefing job", slog.Any(logging.KeyError, err))
		}
		if found && w.runJob(ctx, job) {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(w.cfg.PollInterval):
		}
	}
}

func (w *JobWorker) claim(ctx context.Context) (sqlc.AppBriefingJob, bool, error) {
	var job sqlc.AppBriefingJob
	var sequence int64
	var found bool
	err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		job, err = q.ClaimNextBriefingJob(txCtx, sqlc.ClaimNextBriefingJobParams{
			ClaimedBy:    w.id,
			LeaseSeconds: w.cfg.LeaseTTL.Seconds(),
			MaxAttempts:  w.cfg.MaxAttempts,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to claim briefing job: %w", err)
		}
		found = true
		sequence, err = raiseSequence(txCtx, q, job.FlightID)
		return err
	})
	if err != nil || !found {
		return sqlc.AppBriefingJob{}, false, err
	}
	w.metrics.recordAttempt(job.Attempt)
	w.Publish(job.FlightID, sequence)
	return job, true, nil
}

func (w *JobWorker) renewLease(ctx context.Context, job sqlc.AppBriefingJob, logger *slog.Logger, lost func()) {
	ticker := time.NewTicker(w.cfg.RenewInterval)
	defer ticker.Stop()

	// a local estimate which only decides when to give up, the database clock decides who holds the lease
	leaseEnd := time.Now().Add(w.cfg.LeaseTTL)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-time.After(time.Until(leaseEnd)):
		}

		sent := time.Now()
		attemptEnd := sent.Add(w.txLimit)
		if attemptEnd.After(leaseEnd) {
			attemptEnd = leaseEnd
		}
		renewCtx, cancel := context.WithDeadline(ctx, attemptEnd)
		rows, err := sqlc.New(w.service.pool).RenewBriefingJobLease(renewCtx, sqlc.RenewBriefingJobLeaseParams{
			LeaseSeconds: w.cfg.LeaseTTL.Seconds(),
			ID:           job.ID,
			ClaimedBy:    w.id,
			Attempt:      job.Attempt,
		})
		cancel()

		switch {
		case ctx.Err() != nil:
			return
		case err == nil && rows > 0:
			leaseEnd = sent.Add(w.cfg.LeaseTTL)
		case err == nil:
			logger.InfoContext(ctx, "briefing job no longer held")
			lost()
			return
		case !time.Now().Before(leaseEnd):
			logger.WarnContext(ctx, "briefing job lease lost")
			lost()
			return
		default:
			logger.WarnContext(ctx, "failed to renew briefing job lease", slog.Any(logging.KeyError, err))
		}
	}
}

func (w *JobWorker) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.SweepInterval)
	defer ticker.Stop()

	for {
		for _, task := range []func(context.Context) error{w.sweep, w.deleteOldJobs, w.deleteExpiredSessions, w.measureQueue} {
			if err := task(ctx); err != nil && ctx.Err() == nil {
				w.service.logger.ErrorContext(ctx, "failed to run maintenance",
					slog.Any(logging.KeyError, err))
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweep handles one stale job per transaction until none is left.
func (w *JobWorker) sweep(ctx context.Context) error {
	for {
		var job sqlc.AppBriefingJob
		var sequence int64
		var found bool
		err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
			q := sqlc.New(tx)
			var err error
			job, err = q.SweepStaleBriefingJob(txCtx, sqlc.SweepStaleBriefingJobParams{
				MaxAttempts:      w.cfg.MaxAttempts,
				ErrorCode:        JobErrorLeaseExpired,
				RetentionSeconds: w.cfg.Retention.Seconds(),
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("failed to sweep briefing job: %w", err)
			}
			found = true
			sequence, err = raiseSequence(txCtx, q, job.FlightID)
			return err
		})
		if err != nil || !found {
			return err
		}

		// a newer attempt of the job may run here already
		swept := runKey{jobID: job.ID, attempt: job.Attempt}
		w.stopRuns(func(key runKey) bool { return key == swept })
		if job.State == JobStateExpired {
			w.metrics.recordOutcome(job.State, "")
		} else {
			w.metrics.recordReclaim()
			w.metrics.recordOutcome(job.State, JobErrorLeaseExpired)
		}
		w.jobLogger(job).WarnContext(ctx, "stale briefing job swept", slog.String(logging.KeyState, job.State))
		w.Publish(job.FlightID, sequence)
	}
}

func (w *JobWorker) deleteOldJobs(ctx context.Context) error {
	if err := w.deleteInBatches(ctx, sqlc.New(w.service.pool).DeleteRetiredBriefingJobs); err != nil {
		return fmt.Errorf("failed to delete old briefing jobs: %w", err)
	}
	return nil
}

func (w *JobWorker) deleteExpiredSessions(ctx context.Context) error {
	if err := w.deleteInBatches(ctx, sqlc.New(w.service.pool).DeleteExpiredSessions); err != nil {
		return fmt.Errorf("failed to delete expired sessions: %w", err)
	}
	return nil
}

func (w *JobWorker) deleteInBatches(
	ctx context.Context,
	deleteBatch func(ctx context.Context, batchSize int32) (int64, error),
) error {
	for {
		deleteCtx, cancel := context.WithTimeout(ctx, w.txLimit)
		rows, err := deleteBatch(deleteCtx, cleanupBatchSize)
		cancel()
		if err != nil {
			return err
		}
		if rows < cleanupBatchSize {
			return nil
		}
	}
}

func (w *JobWorker) measureQueue(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, w.txLimit)
	defer cancel()
	stats, err := sqlc.New(w.service.pool).GetBriefingQueueStats(ctx)
	if err != nil {
		return fmt.Errorf("failed to measure the briefing job queue: %w", err)
	}
	w.metrics.recordQueue(stats.QueuedCount, stats.OldestAgeSeconds)
	return nil
}

func (w *JobWorker) release(ctx context.Context) error {
	var jobs []sqlc.AppBriefingJob
	var sequences []int64
	err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		jobs, err = q.ReleaseBriefingJobsByWorker(txCtx, sqlc.ReleaseBriefingJobsByWorkerParams{
			MaxAttempts:      w.cfg.MaxAttempts,
			ErrorCode:        JobErrorWorkerShutdown,
			RetentionSeconds: w.cfg.Retention.Seconds(),
			ClaimedBy:        w.id,
		})
		if err != nil {
			return fmt.Errorf("failed to release briefing jobs: %w", err)
		}
		for _, job := range jobs {
			sequence, raiseErr := raiseSequence(txCtx, q, job.FlightID)
			if raiseErr != nil {
				return raiseErr
			}
			sequences = append(sequences, sequence)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i, job := range jobs {
		class := JobErrorWorkerShutdown
		if job.State == JobStateExpired {
			class = ""
		}
		w.metrics.recordOutcome(job.State, class)
		w.jobLogger(job).InfoContext(ctx, "briefing job released", slog.String(logging.KeyState, job.State))
		w.Publish(job.FlightID, sequences[i])
	}
	return nil
}

func (w *JobWorker) jobLogger(job sqlc.AppBriefingJob) *slog.Logger {
	return w.service.logger.With(
		slog.String(logging.KeyJobID, job.ID.String()),
		slog.String(logging.KeyFlightID, job.FlightID.String()),
		slog.Int(logging.KeyAttempt, int(job.Attempt)),
	)
}
