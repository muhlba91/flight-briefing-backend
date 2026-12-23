package briefing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// outcomeDiscarded labels a run which changed nothing: canceled, superseded, stopped or its flight deleted.
const outcomeDiscarded = "discarded"

type preparedRun struct {
	flight  sqlc.AppFlight
	inputs  loadedEvalInputs
	reports []StationReportInput
}

// runJob runs one claimed job and reports whether the runner may claim the next one at once.
func (w *JobWorker) runJob(ctx context.Context, job sqlc.AppBriefingJob) bool {
	started := time.Now()
	logger := w.jobLogger(job)

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	key := runKey{jobID: job.ID, attempt: job.Attempt}
	w.mu.Lock()
	w.runs[key] = cancelRun
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.runs, key)
		w.mu.Unlock()
	}()

	sequence, err := w.execute(runCtx, job, logger, cancelRun)
	outcome, class := w.settle(runCtx, job, logger, err)
	if outcome == JobStateSucceeded {
		w.Publish(job.FlightID, sequence)
	}
	w.metrics.recordOutcome(outcome, class)
	w.metrics.recordRunDuration(outcome, time.Since(started))
	return outcome != JobStateQueued
}

// execute prepares and finalizes a run while renewing its lease, and turns a panic into an error.
func (w *JobWorker) execute(
	ctx context.Context,
	job sqlc.AppBriefingJob,
	logger *slog.Logger,
	cancelRun context.CancelFunc,
) (sequence int64, err error) { //nolint:nonamedreturns // the recovered panic sets the error
	renewCtx, cancelRenew := context.WithCancel(ctx)
	var renewal sync.WaitGroup
	renewal.Go(func() { w.renewLease(renewCtx, job, logger, cancelRun) })
	stopRenewal := func() {
		cancelRenew()
		renewal.Wait()
	}
	defer stopRenewal()

	defer func() {
		if recovered := recover(); recovered != nil {
			// the value is not logged, it can carry data of the run
			logger.ErrorContext(ctx, "briefing job run panicked", slog.String(logging.KeyStack, string(debug.Stack())))
			err = errRunPanicked
		}
	}()

	// a copy of the service, so that the warnings of the weather fetch carry the job
	service := *w.service
	service.logger = logger

	prepared, err := prepareRun(ctx, &service, job)
	if err != nil {
		return 0, err
	}
	// a canceled fetch looks like missing weather and must not reach a snapshot
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	stopRenewal()

	return w.finalize(ctx, &service, job, prepared)
}

func prepareRun(ctx context.Context, s *Service, job sqlc.AppBriefingJob) (preparedRun, error) {
	q := sqlc.New(s.pool)
	flight, err := q.GetFlightByID(ctx, sqlc.GetFlightByIDParams{ID: job.FlightID, UserID: job.UserID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return preparedRun{}, ErrFlightNotFound
		}
		return preparedRun{}, fmt.Errorf("failed to load flight: %w", err)
	}
	inputs, err := loadFlightInputs(ctx, s, q, s.loadSeedAerodromeBundleTx, flight)
	if err != nil {
		return preparedRun{}, err
	}
	// a retry reuses the reports which are still within their cache TTL
	bypassCache := job.Trigger == TriggerRefresh && job.Attempt == 1
	return preparedRun{
		flight:  flight,
		inputs:  inputs,
		reports: s.fetchAndParseStations(ctx, inputs.selectedStations, inputs.nowUTC, bypassCache),
	}, nil
}

// loadFlightInputs loads the inputs of a stored flight by the rules of a refresh: a deleted aircraft and an
// ended departure window are allowed.
func loadFlightInputs(
	ctx context.Context,
	s *Service,
	q *sqlc.Queries,
	loadBundle func(context.Context, string) (seedAerodromeBundle, error),
	flight sqlc.AppFlight,
) (loadedEvalInputs, error) {
	if flight.TargetAerodrome == nil {
		return loadedEvalInputs{}, ErrAerodromeNotFound
	}
	return s.loadEvaluationInputs(
		ctx,
		q,
		loadBundle,
		flight.UserID,
		*flight.TargetAerodrome,
		flight.EtdUtc,
		toIntPtr(flight.EtdBeforeMin),
		toIntPtr(flight.EtdAfterMin),
		flight.RegistrationID,
		true,
		false,
	)
}

// finalize writes the snapshot in one transaction, only while this run still holds the job and its inputs
// are unchanged. It returns the new briefing sequence of the flight.
func (w *JobWorker) finalize(
	ctx context.Context,
	s *Service,
	job sqlc.AppBriefingJob,
	prepared preparedRun,
) (int64, error) {
	var sequence int64
	err := w.withTx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		flight, err := lockFlightForUpdate(txCtx, q, job.UserID, job.FlightID)
		if err != nil {
			return err
		}
		rows, err := q.FinishBriefingJobSucceeded(txCtx, sqlc.FinishBriefingJobSucceededParams{
			RetentionSeconds: w.cfg.Retention.Seconds(),
			ID:               job.ID,
			ClaimedBy:        w.id,
			Attempt:          job.Attempt,
		})
		if err != nil {
			return fmt.Errorf("failed to finish briefing job: %w", err)
		}
		if rows == 0 {
			return errFenceLost
		}
		inputs, err := reloadInputs(txCtx, s, q, flight, prepared)
		if err != nil {
			return err
		}

		evaluated, err := s.evaluateLoadedQuickCheck(inputs, prepared.reports, *flight.TargetAerodrome, flight.EtdUtc)
		if err != nil {
			return err
		}
		snapshotID, raised, err := appendNextSnapshotTx(
			txCtx,
			q,
			job.UserID,
			job.FlightID,
			job.Trigger,
			s.appVersion,
			evaluated.flightParams,
			evaluated.evalRes,
			evaluated.seedState,
		)
		if err != nil {
			return err
		}
		sequence = raised
		if _, err = q.SetBriefingJobSnapshot(txCtx, sqlc.SetBriefingJobSnapshotParams{
			SnapshotID: snapshotID,
			ID:         job.ID,
		}); err != nil {
			return fmt.Errorf("failed to link the snapshot to its job: %w", err)
		}
		return nil
	})
	return sequence, err
}

func reloadInputs(
	ctx context.Context,
	s *Service,
	q *sqlc.Queries,
	flight sqlc.AppFlight,
	prepared preparedRun,
) (loadedEvalInputs, error) {
	if !flightBriefingInputsEqual(flight, prepared.flight) {
		return loadedEvalInputs{}, errInputsChanged
	}

	loadBundle := func(bundleCtx context.Context, icao string) (seedAerodromeBundle, error) {
		return loadSeedAerodromeBundle(bundleCtx, q, icao)
	}
	inputs, err := loadFlightInputs(ctx, s, q, loadBundle, flight)
	// it was there at the start, so the seed changed and the next attempt decides
	if errors.Is(err, ErrAerodromeNotFound) {
		return loadedEvalInputs{}, errInputsChanged
	}
	if err != nil {
		return loadedEvalInputs{}, err
	}
	if !seedStatesEqual(inputs.seedState, prepared.inputs.seedState) ||
		!reflect.DeepEqual(inputs.selectedStations, prepared.inputs.selectedStations) ||
		!reflect.DeepEqual(inputs.missingPinnedStations, prepared.inputs.missingPinnedStations) {
		return loadedEvalInputs{}, errInputsChanged
	}
	return inputs, nil
}

// settle decides what becomes of a job after its run and returns the outcome and failure class.
func (w *JobWorker) settle(
	ctx context.Context,
	job sqlc.AppBriefingJob,
	logger *slog.Logger,
	runErr error,
) (string, string) {
	switch {
	case runErr == nil:
		logger.DebugContext(ctx, "briefing job succeeded")
		return JobStateSucceeded, ""
	case ctx.Err() != nil:
		// the cancel, the sweeper or the release of this worker owns the state now
		logger.InfoContext(ctx, "briefing job run stopped")
		return outcomeDiscarded, ""
	case errors.Is(runErr, ErrFlightNotFound):
		logger.DebugContext(ctx, "flight of the briefing job is gone")
		return outcomeDiscarded, ""
	case errors.Is(runErr, errFenceLost):
		logger.InfoContext(ctx, "briefing job run discarded", slog.Any(logging.KeyError, runErr))
		return outcomeDiscarded, ""
	}

	class := JobErrorInternal
	permanent := false
	switch {
	case errors.Is(runErr, ErrAerodromeNotFound):
		class, permanent = JobErrorAerodromeNotFound, true
	case errors.Is(runErr, errInputsChanged), errors.Is(runErr, ErrConflict):
		class = JobErrorInputsChanged
	}
	logger.WarnContext(ctx, "briefing job run failed", slog.Any(logging.KeyError, runErr))

	outcome, err := w.requeueOrFail(ctx, job, class, permanent)
	if err != nil {
		// the lease runs out and the sweeper takes the job over
		logger.ErrorContext(ctx, "failed to update the briefing job", slog.Any(logging.KeyError, err))
		return outcomeDiscarded, class
	}
	return outcome, class
}

// requeueOrFail ends an attempt and returns the new state of the job, or discarded when this run no longer
// holds it.
func (w *JobWorker) requeueOrFail(
	ctx context.Context,
	job sqlc.AppBriefingJob,
	class string,
	permanent bool,
) (string, error) {
	outcome := outcomeDiscarded
	var sequence int64
	err := w.withTx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		state := JobStateQueued
		var rows int64
		var err error
		if permanent || job.Attempt >= w.cfg.MaxAttempts {
			state = JobStateFailed
			rows, err = q.FailBriefingJob(txCtx, sqlc.FailBriefingJobParams{
				ErrorCode:        class,
				RetentionSeconds: w.cfg.Retention.Seconds(),
				ID:               job.ID,
				ClaimedBy:        w.id,
				Attempt:          job.Attempt,
			})
		} else {
			rows, err = q.RequeueBriefingJob(txCtx, sqlc.RequeueBriefingJobParams{
				ID:        job.ID,
				ClaimedBy: w.id,
				Attempt:   job.Attempt,
			})
		}
		if err != nil {
			return fmt.Errorf("failed to move briefing job to %q: %w", state, err)
		}
		if rows == 0 {
			return nil
		}
		outcome = state
		sequence, err = raiseSequence(txCtx, q, job.FlightID)
		return err
	})
	if err != nil {
		return outcomeDiscarded, err
	}
	if outcome != outcomeDiscarded {
		w.Publish(job.FlightID, sequence)
	}
	return outcome, nil
}
