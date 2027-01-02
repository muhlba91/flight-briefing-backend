package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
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

	prepared, err := w.prepareRun(ctx, &service, job)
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

func (w *JobWorker) prepareRun(ctx context.Context, s *Service, job sqlc.AppBriefingJob) (preparedRun, error) {
	loadCtx, cancel := context.WithTimeout(ctx, w.txLimit)
	defer cancel()
	q := sqlc.New(s.pool)
	flight, err := q.GetFlightByID(loadCtx, sqlc.GetFlightByIDParams{ID: job.FlightID, UserID: job.UserID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return preparedRun{}, ErrFlightNotFound
		}
		return preparedRun{}, fmt.Errorf("failed to load flight: %w", err)
	}
	inputs, err := loadFlightInputs(loadCtx, s, q, s.loadSeedAerodromeBundleTx, flight)
	if err != nil {
		return preparedRun{}, err
	}
	reports, err := w.fetchStations(ctx, s, job, inputs)
	if err != nil {
		return preparedRun{}, err
	}
	return preparedRun{flight: flight, inputs: inputs, reports: reports}, nil
}

// fetchStations fetches every station on its own and writes the progress of the job after each one. All
// fetches start together, so their deadlines bound the whole step. All progress writes are done when it returns.
func (w *JobWorker) fetchStations(
	ctx context.Context,
	s *Service,
	job sqlc.AppBriefingJob,
	inputs loadedEvalInputs,
) ([]StationReportInput, error) {
	type fetched struct {
		index  int
		report StationReportInput
		ok     bool
	}
	selected := inputs.stations()
	progress := JobProgress{Stage: JobStageFetching, Stations: make([]StationProgress, len(selected))}
	for i, sel := range selected {
		progress.Stations[i] = StationProgress{ICAO: sel.Station.ICAO, Status: StationStatusPending}
	}
	if len(selected) == 0 {
		progress.Stage = JobStageEvaluating
	}
	w.writeProgress(ctx, s.logger, job, progress)

	windowStarts := s.windowStarts(inputs)
	results := make(chan fetched, len(selected))
	for i, sel := range selected {
		go func() {
			result := fetched{index: i}
			// a panic here would end the process, and runJob cannot recover it
			defer func() {
				if recovered := recover(); recovered != nil {
					s.logger.ErrorContext(ctx, "briefing job run panicked",
						slog.String(logging.KeyStack, string(debug.Stack())))
				}
				results <- result
			}()
			result.report = s.fetchAndParseStations(ctx, []weather.SelectedStation{sel}, windowStarts,
				inputs.nowUTC)[0]
			result.ok = true
		}()
	}

	reports := make([]StationReportInput, len(selected))
	var err error
	for pending := len(selected) - 1; pending >= 0; pending-- {
		result := <-results
		if !result.ok {
			err = errRunPanicked
		}
		if err != nil {
			continue
		}
		reports[result.index] = result.report
		progress.Stations[result.index].Status = stationStatus(result.report, inputs.nowUTC)
		if pending == 0 {
			progress.Stage = JobStageEvaluating
		}
		w.writeProgress(ctx, s.logger, job, progress)
	}
	return reports, err
}

// stationStatus compares the reports which were fetched and read with those the station issues. A NIL or canceled
// report counts as none, as in the evaluation. It says nothing else about their content. A TAF which was asked for
// beside a newer one has to be valid at nowUTC.
func stationStatus(r StationReportInput, nowUTC time.Time) string {
	hasMetar := r.Metar != nil && !r.Metar.IsNil && !r.Metar.IsCanceled
	hasTaf := r.Taf != nil && !r.Taf.IsNil && !r.Taf.IsCanceled
	missesMetar := !hasMetar && r.Selected.Station.SupportsReport(sourceMetar)
	missesTaf := !hasTaf && r.Selected.Station.SupportsReport(sourceTaf) ||
		r.Replaced != nil && !r.Replaced.validAt(nowUTC)
	answered := (r.MetarFetched || r.TafFetched) &&
		r.MetarFetchErr == nil && r.MetarParseErr == nil && r.TafFetchErr == nil && r.TafParseErr == nil
	switch {
	case !hasMetar && !hasTaf && answered:
		return StationStatusNoReport
	case !hasMetar && !hasTaf:
		return StationStatusFailed
	case missesMetar || missesTaf:
		return StationStatusPartial
	default:
		return StationStatusDone
	}
}

// writeProgress stores the progress while this run still holds the job. A failure is only logged: the progress
// informs the client and decides nothing.
func (w *JobWorker) writeProgress(
	ctx context.Context,
	logger *slog.Logger,
	job sqlc.AppBriefingJob,
	progress JobProgress,
) {
	var sequence, rows int64
	err := func() error {
		encoded, err := json.Marshal(progress)
		if err != nil {
			return fmt.Errorf("failed to encode the progress: %w", err)
		}
		return db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
			q := sqlc.New(tx)
			rows, err = q.SetBriefingJobProgress(txCtx, sqlc.SetBriefingJobProgressParams{
				Progress:  encoded,
				ID:        job.ID,
				ClaimedBy: w.id,
				Attempt:   job.Attempt,
			})
			if err != nil {
				return fmt.Errorf("failed to set the progress: %w", err)
			}
			if rows == 0 {
				return nil
			}
			sequence, err = raiseSequence(txCtx, q, job.FlightID)
			return err
		})
	}()
	if err != nil {
		if ctx.Err() == nil {
			logger.WarnContext(ctx, "failed to write briefing job progress", slog.Any(logging.KeyError, err))
		}
		return
	}
	if rows > 0 {
		w.Publish(job.FlightID, sequence)
	}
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
	if flight.RouteID != nil {
		stored, err := loadStoredRoute(ctx, q, flight.UserID, *flight.RouteID)
		if err != nil {
			return loadedEvalInputs{}, err
		}
		return s.loadRouteInputs(ctx, q, loadBundle, flight, stored)
	}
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
		db.ToIntPtr(flight.EtdBeforeMin),
		db.ToIntPtr(flight.EtdAfterMin),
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
	err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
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

		evaluated, err := s.evaluateRun(txCtx, q, job, inputs, prepared.reports)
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

// evaluateRun rates the reports of a run, with those of the shown briefing for the failed requests. It returns
// errWeatherUnavailable when the flight shows a briefing which stays, as keepsBriefing decides.
func (s *Service) evaluateRun(
	ctx context.Context,
	q *sqlc.Queries,
	job sqlc.AppBriefingJob,
	inputs loadedEvalInputs,
	reports []StationReportInput,
) (evaluatedFlight, error) {
	var shown *SnapshotDetail
	row, err := q.GetLatestSnapshotByFlightID(ctx, sqlc.GetLatestSnapshotByFlightIDParams{
		FlightID: job.FlightID,
		UserID:   job.UserID,
	})
	if err == nil {
		loaded, loadErr := loadSnapshotDetail(ctx, q, job.UserID, row)
		if loadErr != nil {
			return evaluatedFlight{}, fmt.Errorf("failed to load the shown briefing: %w", loadErr)
		}
		shown = &loaded
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return evaluatedFlight{}, fmt.Errorf("failed to load the shown briefing: %w", err)
	}

	rated := reports
	if shown != nil {
		rated = carryOver(*shown, reports, inputs.nowUTC, s.rules.MetarStaleAfterMin())
		inputs.shown = shown
	}
	evaluated, err := s.evaluateLoaded(inputs, rated)
	if err != nil {
		return evaluatedFlight{}, err
	}
	// only a refresh asks for nothing but new weather, so any other run writes what it got. The rule compares what
	// the run was answered, and the error rolls the success back
	if job.Trigger == TriggerRefresh && shown != nil &&
		keepsBriefing(*shown, evaluated, buildEvalInput(inputs, reports, s.rules, s.maxStations)) {
		return evaluatedFlight{}, errWeatherUnavailable
	}
	return evaluated, nil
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
		!slices.EqualFunc(inputs.aerodromes, prepared.inputs.aerodromes, sameStations) {
		return loadedEvalInputs{}, errInputsChanged
	}
	return inputs, nil
}

// sameStations reports whether the reports fetched for an aerodrome still fit it.
func sameStations(a, b loadedAerodrome) bool {
	return reflect.DeepEqual(a.selectedStations, b.selectedStations) &&
		reflect.DeepEqual(a.missingPinnedStations, b.missingPinnedStations) &&
		reflect.DeepEqual(a.stationsOverLimit, b.stationsOverLimit)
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
	// no retry: the user sees at once that the briefing stays
	case errors.Is(runErr, errWeatherUnavailable):
		class, permanent = JobErrorWeatherUnavailable, true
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
	if outcome == JobStateExpired {
		class = ""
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
	err := db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		state := JobStateFailed
		var err error
		if permanent || job.Attempt >= w.cfg.MaxAttempts {
			var rows int64
			rows, err = q.FailBriefingJob(txCtx, sqlc.FailBriefingJobParams{
				ErrorCode:        class,
				RetentionSeconds: w.cfg.Retention.Seconds(),
				ID:               job.ID,
				ClaimedBy:        w.id,
				Attempt:          job.Attempt,
			})
			if err == nil && rows == 0 {
				return nil
			}
		} else {
			state, err = q.RequeueBriefingJob(txCtx, sqlc.RequeueBriefingJobParams{
				RetentionSeconds: w.cfg.Retention.Seconds(),
				ID:               job.ID,
				ClaimedBy:        w.id,
				Attempt:          job.Attempt,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
		}
		if err != nil {
			return fmt.Errorf("failed to end the attempt of the briefing job: %w", err)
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
