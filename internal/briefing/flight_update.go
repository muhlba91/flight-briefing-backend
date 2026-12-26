package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

// UpdateFlight changes a flight, in one transaction for all sent values. Another departure time, aircraft or
// alternate hides the earlier snapshots, removes the mark, cancels an active job and queues a new one. A full queue
// changes nothing. The refresh cooldown does not apply.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
// params: New values, at least one of them set.
func (w *JobWorker) UpdateFlight(
	ctx context.Context,
	userID, flightID uuid.UUID,
	params UpdateFlightParams,
) (FlightDetail, error) {
	if w.service.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	if w.service.rules == nil {
		return FlightDetail{}, ErrNilRules
	}
	params, err := validateUpdateFlightParams(params)
	if err != nil {
		return FlightDetail{}, err
	}

	var edit flightEdit
	err = db.WithTx(ctx, w.service.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var txErr error
		edit, txErr = w.updateFlightTx(txCtx, sqlc.New(tx), userID, flightID, params)
		return txErr
	})
	if err != nil {
		return FlightDetail{}, err
	}
	if edit.canceled != nil {
		w.endCanceled(*edit.canceled)
	}
	if edit.changed {
		w.Publish(flightID, edit.sequence)
	}
	return edit.detail, nil
}

// flightEdit is what an edit did, for the steps after its commit.
type flightEdit struct {
	detail FlightDetail
	// changed is true when a value of the briefing changed, then a job was queued with this sequence
	changed  bool
	sequence int64
	// canceled is the job which the edit ended, or nil
	canceled *sqlc.AppBriefingJob
}

// updateFlightTx locks the flight first, so that all checks see the values which are saved.
func (w *JobWorker) updateFlightTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID, flightID uuid.UUID,
	params UpdateFlightParams,
) (flightEdit, error) {
	flight, err := lockFlightForUpdate(ctx, q, userID, flightID)
	if err != nil {
		return flightEdit{}, err
	}
	next := applyFlightValues(flight, params)
	edit := flightEdit{changed: !flightBriefingInputsEqual(flight, next)}
	if edit.changed {
		if err = w.service.checkFlightChange(ctx, q, flight, &next); err != nil {
			return flightEdit{}, err
		}
	}
	if edit.changed || params.Title != nil || params.Description != nil {
		if next, err = saveFlight(ctx, q, next, params, edit.changed); err != nil {
			return flightEdit{}, err
		}
	}
	if edit.changed {
		if edit.canceled, edit.sequence, err = w.replaceJob(ctx, q, userID, flightID); err != nil {
			return flightEdit{}, err
		}
	}
	edit.detail, err = loadFlightDetailInTx(ctx, q, userID, next)
	return edit, err
}

// validateUpdateFlightParams returns the params with trimmed texts and an upper case alternate.
func validateUpdateFlightParams(params UpdateFlightParams) (UpdateFlightParams, error) {
	if params.Title == nil && params.Description == nil && params.ETDUTC == nil && !params.SetRegistration &&
		params.AlternateICAO == nil {
		return UpdateFlightParams{}, &ValidationError{Messages: []profiles.Message{{
			Severity: profiles.SeverityError,
			Code:     "required",
			Message:  "give at least one of title, description, etd_utc, registration_id or alternate_icao",
		}}}
	}
	var msgs []profiles.Message
	if params.Title != nil {
		title, titleMsgs := validateFlightTitle(*params.Title)
		params.Title, msgs = &title, append(msgs, titleMsgs...)
	}
	if params.Description != nil {
		description, descriptionMsgs := validateFlightDescription(*params.Description)
		msgs = append(msgs, descriptionMsgs...)
		if description == nil {
			description = new("")
		}
		params.Description = description
	}
	if params.ETDUTC != nil {
		msgs = appendETDValidation(msgs, *params.ETDUTC)
	}
	if params.AlternateICAO != nil && *params.AlternateICAO != "" {
		icao := strings.ToUpper(strings.TrimSpace(*params.AlternateICAO))
		if !profiles.IsValidICAO(icao) {
			msgs = append(msgs, invalidText(fieldAlternateICAO, "invalid_aerodrome_icao",
				"alternate_icao must be a 4-character ICAO code, or null for no alternate")...)
		}
		params.AlternateICAO = &icao
	}
	if len(msgs) > 0 {
		return UpdateFlightParams{}, &ValidationError{Messages: msgs}
	}
	return params, nil
}

// applyFlightValues returns the flight with the sent values which a briefing depends on. The code which the flight
// already has keeps its position; another one has none until checkFlightChange.
func applyFlightValues(flight sqlc.AppFlight, params UpdateFlightParams) sqlc.AppFlight {
	next := flight
	if params.ETDUTC != nil {
		// the precision of the database, so that the stored time sent again is no change
		next.EtdUtc = params.ETDUTC.UTC().Truncate(time.Microsecond)
	}
	if params.SetRegistration {
		next.RegistrationID = params.RegistrationID
	}
	if code := params.AlternateICAO; code != nil &&
		(*code == "" || flight.AlternateIcao == nil || *flight.AlternateIcao != *code) {
		next.AlternateIcao, next.AlternateLat, next.AlternateLon = optionalText(*code), nil, nil
	}
	return next
}

// checkFlightChange checks the flight as it would be after the change and gives a new alternate its position and
// name. The caller holds the flight lock.
func (s *Service) checkFlightChange(
	ctx context.Context,
	q *sqlc.Queries,
	flight sqlc.AppFlight,
	next *sqlc.AppFlight,
) error {
	inputs, err := s.loadTimeInputs(
		ctx, q, next.UserID, next.EtdUtc, db.ToIntPtr(next.EtdBeforeMin), db.ToIntPtr(next.EtdAfterMin), false,
	)
	if err != nil {
		return err
	}

	var msgs []profiles.Message
	if next.EtdUtc.Add(time.Duration(inputs.effectiveAfter) * time.Minute).Before(inputs.nowUTC) {
		msgs = append(msgs, invalidText(fieldETDUTC, "departure_window_ended",
			reasonPastDepWindow+", choose a later etd_utc")...)
	}
	switch {
	case next.RouteID != nil && next.RegistrationID == nil:
		msgs = append(msgs, noAircraft()...)
	case next.RouteID == nil && next.AlternateIcao != nil:
		msgs = append(msgs, alternateWithoutRoute()...)
	}
	if len(msgs) > 0 {
		return &ValidationError{Messages: msgs}
	}
	seed, _, err := loadSeedInfo(ctx, q)
	if err != nil {
		return err
	}
	if seed.ID == nil {
		return ErrNoReferenceData
	}
	// an aircraft which stays may have been deleted or set inactive since, as for a refresh
	if next.RegistrationID != nil && !uuidPtrEqual(flight.RegistrationID, next.RegistrationID) {
		if err = lockActiveRegistrationForFlight(ctx, q, next.UserID, *next.RegistrationID); err != nil {
			return err
		}
	}
	if next.RouteID != nil {
		return s.checkRouteChange(ctx, q, flight, next)
	}
	if next.TargetAerodrome == nil {
		return ErrAerodromeNotFound
	}
	// a run could never succeed, and the briefing it replaces would be gone
	_, err = q.GetSeedAerodromeByVersionAndICAO(ctx, sqlc.GetSeedAerodromeByVersionAndICAOParams{
		VersionID: *seed.ID,
		Icao:      *next.TargetAerodrome,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAerodromeNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to load the aerodrome: %w", err)
	}
	return nil
}

func (s *Service) checkRouteChange(
	ctx context.Context,
	q *sqlc.Queries,
	flight sqlc.AppFlight,
	next *sqlc.AppFlight,
) error {
	stored, err := loadStoredRoute(ctx, q, next.UserID, *next.RouteID)
	if err != nil {
		return err
	}
	aerodromes, err := q.ListCurrentSeedAerodromes(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to list seed aerodromes: %w", err)
	}
	// without an alternate nothing of the stored name is shown
	if next.AlternateIcao != nil && !strPtrEqual(flight.AlternateIcao, next.AlternateIcao) {
		if err = s.replaceAlternate(ctx, q, next, stored.meta, aerodromes); err != nil {
			return err
		}
	}
	aircraft, err := loadAircraftInput(ctx, q, next.UserID, *next.RegistrationID, true)
	if err != nil {
		return err
	}
	if resolveStoredRoute(stored, *next, aerodromes, aircraft).Totals.ETAUTC == nil {
		return &ValidationError{Messages: noCruiseSpeed()}
	}
	return nil
}

// replaceAlternate gives the flight the position of its new alternate as the creation of a flight does, and stores
// its name with the route, so that it does not appear under the name of the one before.
func (s *Service) replaceAlternate(
	ctx context.Context,
	q *sqlc.Queries,
	flight *sqlc.AppFlight,
	meta routeMeta,
	aerodromes []sqlc.ListCurrentSeedAerodromesRow,
) error {
	alternate, err := s.alternateOfCode(ctx, q, *flight, *flight.AlternateIcao, aerodromes)
	if err != nil {
		return err
	}
	flight.AlternateLat, flight.AlternateLon, meta.AlternateName = alternate.Lat, alternate.Lon, alternate.Name
	encoded, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("failed to encode the route: %w", err)
	}
	if err = q.UpdateRouteMeta(ctx, sqlc.UpdateRouteMetaParams{
		ID: *flight.RouteID, UserID: flight.UserID, PlanMeta: encoded,
	}); err != nil {
		return fmt.Errorf("failed to update the route: %w", err)
	}
	return nil
}

// alternateOfCode returns the alternate of a code as the creation of a route flight would. When the stored files
// cannot be read anymore, only the code is known, as for one which they do not have.
func (s *Service) alternateOfCode(
	ctx context.Context,
	q *sqlc.Queries,
	flight sqlc.AppFlight,
	code string,
	aerodromes []sqlc.ListCurrentSeedAerodromesRow,
) (*RouteAlternate, error) {
	b := &routeBuilder{aerodromes: aerodromes}
	if b.aerodrome(code) != nil {
		return b.chosenAlternate(code), nil
	}
	// without reference data the files of the route can know the position and the name
	files, err := q.GetRouteFiles(ctx, sqlc.GetRouteFilesParams{ID: *flight.RouteID, UserID: flight.UserID})
	if err != nil {
		return nil, fmt.Errorf("failed to load the route files: %w", err)
	}
	params := RoutePreviewParams{FlightPlanXML: string(files.SourceFile)}
	if files.GpxFile != nil {
		params.GPXXML = new(string(files.GpxFile))
	}
	if b, err = parseRouteFiles(params); err != nil {
		// without the error, which can quote the file
		s.logger.WarnContext(
			ctx,
			"failed to parse the stored route files",
			slog.String(logging.KeyFlightID, flight.ID.String()),
		)
		return &RouteAlternate{ICAO: &code}, nil //nolint:nilerr // the code alone is a valid alternate
	}
	b.aerodromes = aerodromes
	return b.chosenAlternate(code), nil
}

func saveFlight(
	ctx context.Context,
	q *sqlc.Queries,
	next sqlc.AppFlight,
	params UpdateFlightParams,
	changed bool,
) (sqlc.AppFlight, error) {
	if params.Title != nil {
		routeName, err := automaticRouteName(ctx, q, next.UserID, *params.Title, next.RouteID)
		if err != nil {
			return sqlc.AppFlight{}, err
		}
		next.Title = titleOrAutomatic(*params.Title, routeName, next.TargetAerodrome)
	}
	if params.Description != nil {
		next.Description = optionalText(*params.Description)
	}
	saved, err := q.UpdateFlight(ctx, sqlc.UpdateFlightParams{
		ID:             next.ID,
		UserID:         next.UserID,
		Title:          next.Title,
		Description:    next.Description,
		EtdUtc:         next.EtdUtc,
		RegistrationID: next.RegistrationID,
		AlternateIcao:  next.AlternateIcao,
		AlternateLat:   next.AlternateLat,
		AlternateLon:   next.AlternateLon,
		Changed:        changed,
	})
	if err != nil {
		return sqlc.AppFlight{}, fmt.Errorf("failed to update flight: %w", err)
	}
	return saved, nil
}

// replaceJob cancels the active job of a changed flight and queues one with the new values. It returns the canceled
// job, or nil, and the new briefing sequence. The caller holds the flight lock.
func (w *JobWorker) replaceJob(
	ctx context.Context,
	q *sqlc.Queries,
	userID, flightID uuid.UUID,
) (*sqlc.AppBriefingJob, int64, error) {
	var canceled *sqlc.AppBriefingJob
	job, err := q.CancelBriefingJob(ctx, sqlc.CancelBriefingJobParams{
		RetentionSeconds: w.cfg.Retention.Seconds(),
		CancelReason:     CancelReasonSuperseded,
		FlightID:         flightID,
		UserID:           userID,
	})
	switch {
	case err == nil:
		canceled = &job
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, 0, fmt.Errorf("failed to cancel the replaced briefing job: %w", err)
	}
	// after the cancel, so that the replaced job does not fill the queue
	if err = w.checkQueueLimits(ctx, q, userID); err != nil {
		return nil, 0, err
	}
	_, existing, sequence, err := w.queueJob(ctx, q, userID, flightID, TriggerEdit)
	if err != nil {
		return nil, 0, err
	}
	// an old job must not stand in for the new values
	if existing {
		return nil, 0, ErrConflict
	}
	return canceled, sequence, nil
}
