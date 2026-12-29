package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

type regView struct {
	ID           uuid.UUID
	Registration string
	TypeID       uuid.UUID
	TypeCode     string
	TypeName     string
	Active       bool
}

// ListRegistrations lists the authenticated user's undeleted registrations and resolves the preferred aircraft.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) ListRegistrations(
	ctx context.Context,
	_ ListRegistrationsRequestObject,
) (ListRegistrationsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ListRegistrations401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}

	var resp ListRegistrations200JSONResponse
	err := db.WithReadTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var loadErr error
		resp, loadErr = loadRegistrationList(txCtx, sqlc.New(tx), sess.UserID)
		return loadErr
	})
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list registrations", slog.Any(logging.KeyError, err))
		return ListRegistrationsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return resp, nil
}

func loadRegistrationList(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
) (ListRegistrations200JSONResponse, error) {
	var none ListRegistrations200JSONResponse
	preferredID, err := loadPreferredRegistrationID(ctx, q, userID)
	if err != nil {
		return none, err
	}
	regRows, err := q.ListRegistrations(ctx, userID)
	if err != nil {
		return none, fmt.Errorf("failed to query registrations: %w", err)
	}
	lastUsed, err := q.GetLastUsedActiveRegistration(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return none, fmt.Errorf("failed to load last used registration: %w", err)
	}

	// per-item revision queries are kept for simplicity given the small per-user registration count
	items := make([]RegistrationDetail, 0, len(regRows))
	for _, r := range regRows {
		isPref := preferredID != nil && *preferredID == r.ID
		detail, loadErr := loadRegistrationDetail(ctx, q, regView{
			ID:           r.ID,
			Registration: r.Registration,
			TypeID:       r.TypeID,
			TypeCode:     r.TypeCode,
			TypeName:     r.TypeName,
			Active:       r.Active,
		}, userID, isPref, nil)
		if loadErr != nil {
			return none, loadErr
		}
		items = append(items, detail)
	}

	// sort active preferred first, then active alphabetical, then inactive alphabetical
	slices.SortStableFunc(items, compareRegistrationDetail)

	resolvedID, source, prefInactive := briefing.ResolvePreferredAircraft(
		preferredID,
		regRows,
		lastUsed,
	)
	return ListRegistrations200JSONResponse{
		Items:                   items,
		PreferredRegistrationId: uuidPtrToOpenAPI(preferredID),
		ResolvedRegistrationId:  uuidPtrToOpenAPI(resolvedID),
		ResolutionSource:        AircraftResolutionSource(source),
		PreferredInactive:       prefInactive,
	}, nil
}

// CreateRegistration creates a new aircraft registration with an initial unverified revision.
// ctx: The request context.
// request: The registration creation payload.
func (h Handler) CreateRegistration(
	ctx context.Context,
	request CreateRegistrationRequestObject,
) (CreateRegistrationResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return CreateRegistration401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if request.Body == nil {
		return CreateRegistrationdefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	data := toProfileRegistrationData(request.Body.Data)
	active := request.Body.Active
	var saved registrationSaveResult
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		typeRow, typeMTOW, found, lookupErr := loadParentTypeAndMTOW(txCtx, tq, request.Body.TypeId, sess.UserID)
		if lookupErr != nil {
			return lookupErr
		}
		if !found {
			return errTypeNotFound
		}
		var saveErr error
		saved, saveErr = h.validateAndSaveRegistrationTx(
			txCtx,
			tq,
			sess.UserID,
			nil,
			false,
			typeRow,
			typeMTOW,
			request.Body.Registration,
			&active,
			data,
			nil,
			nil,
		)
		return saveErr
	})
	if err != nil {
		if errors.Is(err, errTypeNotFound) {
			return CreateRegistration404JSONResponse(
				codedError(http.StatusNotFound, ErrorCodeAircraftTypeNotFound),
			), nil
		}
		if errors.Is(err, errNotFound) {
			return CreateRegistration404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		if conflict, isConflict := conflictError(err); isConflict {
			return CreateRegistration409JSONResponse(conflict), nil
		}
		h.log().ErrorContext(ctx, "failed to create registration", slog.Any(logging.KeyError, err))
		return CreateRegistrationdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	if profiles.HasErrors(saved.messages) {
		return CreateRegistration422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(saved.messages),
		}, nil
	}
	return CreateRegistration201JSONResponse(saved.detail), nil
}

// GetRegistration returns a single undeleted registration owned by the authenticated user.
// ctx: The request context.
// request: The registration identifier.
func (h Handler) GetRegistration(
	ctx context.Context,
	request GetRegistrationRequestObject,
) (GetRegistrationResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetRegistration401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	var detail RegistrationDetail
	err := db.WithReadTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var loadErr error
		detail, loadErr = loadOwnRegistration(txCtx, sqlc.New(tx), request.Id, sess.UserID)
		return loadErr
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			return GetRegistration404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to load registration detail", slog.Any(logging.KeyError, err))
		return GetRegistrationdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return GetRegistration200JSONResponse(detail), nil
}

// loadPreferredRegistrationID reads the preferred registration without creating a missing settings row, which a
// read transaction cannot.
func loadPreferredRegistrationID(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) (*uuid.UUID, error) {
	row, err := q.GetSettings(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("failed to load settings: %w", err)
	}
	return row.PreferredRegistrationID, nil
}

func loadOwnRegistration(
	ctx context.Context,
	q *sqlc.Queries,
	regID, userID uuid.UUID,
) (RegistrationDetail, error) {
	row, err := q.GetRegistrationByID(ctx, sqlc.GetRegistrationByIDParams{ID: regID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return RegistrationDetail{}, errNotFound
	}
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to fetch registration: %w", err)
	}
	return loadSavedRegistrationDetail(ctx, q, userID, regView{
		ID:           row.ID,
		Registration: row.Registration,
		TypeID:       row.TypeID,
		TypeCode:     row.TypeCode,
		TypeName:     row.TypeName,
		Active:       row.Active,
	}, nil)
}

// UpdateRegistration updates a registration by appending a new unverified revision with optimistic locking.
// ctx: The request context.
// request: The registration identifier and updated payload.
func (h Handler) UpdateRegistration(
	ctx context.Context,
	request UpdateRegistrationRequestObject,
) (UpdateRegistrationResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return UpdateRegistration401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if request.Body == nil {
		return UpdateRegistrationdefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	data := toProfileRegistrationData(request.Body.Data)
	targetID := request.Id
	active := request.Body.Active
	baseRev := request.Body.BaseRevNo
	var saved registrationSaveResult
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		typeRow, typeMTOW, found, lookupErr := loadParentTypeAndMTOW(txCtx, tq, request.Body.TypeId, sess.UserID)
		if lookupErr != nil {
			return lookupErr
		}
		if !found {
			// a missing aircraft in the path comes first; read here, as the type has to be locked before it
			if _, regErr := tq.GetRegistrationByID(txCtx, sqlc.GetRegistrationByIDParams{
				ID: targetID, UserID: sess.UserID,
			}); regErr != nil {
				return fmt.Errorf("failed to look up registration: %w", regErr)
			}
			return errTypeNotFound
		}
		var saveErr error
		saved, saveErr = h.validateAndSaveRegistrationTx(
			txCtx,
			tq,
			sess.UserID,
			&targetID,
			false,
			typeRow,
			typeMTOW,
			request.Body.Registration,
			&active,
			data,
			&baseRev,
			nil,
		)
		return saveErr
	})
	if err != nil {
		if errors.Is(err, errTypeNotFound) {
			return UpdateRegistration404JSONResponse(
				codedError(http.StatusNotFound, ErrorCodeAircraftTypeNotFound),
			), nil
		}
		if errors.Is(err, errNotFound) || errors.Is(err, pgx.ErrNoRows) {
			return UpdateRegistration404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		if conflict, isConflict := conflictError(err); isConflict {
			return UpdateRegistration409JSONResponse(conflict), nil
		}
		h.log().ErrorContext(ctx, "failed to update registration", slog.Any(logging.KeyError, err))
		return UpdateRegistrationdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	if profiles.HasErrors(saved.messages) {
		return UpdateRegistration422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(saved.messages),
		}, nil
	}
	return UpdateRegistration200JSONResponse(saved.detail), nil
}

// DeleteRegistration hard-deletes an unused registration or soft-deletes one referenced by flights.
// ctx: The request context.
// request: The registration identifier.
func (h Handler) DeleteRegistration(
	ctx context.Context,
	request DeleteRegistrationRequestObject,
) (DeleteRegistrationResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return DeleteRegistration401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}

	regID := request.Id
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, lockErr := q.GetRegistrationByIDForUpdate(txCtx, sqlc.GetRegistrationByIDForUpdateParams{
			ID:     regID,
			UserID: sess.UserID,
		}); lockErr != nil {
			if errors.Is(lockErr, pgx.ErrNoRows) {
				return errNotFound
			}
			return fmt.Errorf("failed to lock registration for delete: %w", lockErr)
		}

		if clearErr := q.ClearPreferredRegistrationIfMatches(txCtx, sqlc.ClearPreferredRegistrationIfMatchesParams{
			UserID:                  sess.UserID,
			PreferredRegistrationID: &regID,
		}); clearErr != nil {
			return fmt.Errorf("failed to clear preferred registration setting: %w", clearErr)
		}

		flightCount, countErr := q.CountFlightsByRegistration(txCtx, sqlc.CountFlightsByRegistrationParams{
			UserID:         sess.UserID,
			RegistrationID: &regID,
		})
		if countErr != nil {
			return fmt.Errorf("failed to count flights for registration: %w", countErr)
		}

		if flightCount > 0 {
			if _, delErr := q.SoftDeleteRegistration(txCtx, sqlc.SoftDeleteRegistrationParams{
				ID:     regID,
				UserID: sess.UserID,
			}); delErr != nil {
				return fmt.Errorf("failed to soft-delete registration: %w", delErr)
			}
			return nil
		}

		if _, delErr := q.HardDeleteRegistration(txCtx, sqlc.HardDeleteRegistrationParams{
			ID:     regID,
			UserID: sess.UserID,
		}); delErr != nil {
			return fmt.Errorf("failed to hard-delete registration: %w", delErr)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			return DeleteRegistration404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to delete registration", slog.Any(logging.KeyError, err))
		return DeleteRegistrationdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return DeleteRegistration204Response{}, nil
}

// SetRegistrationPerfOptions sets or removes the preferred cruise settings of a registration without a revision.
// ctx: The request context.
// request: The registration identifier and the settings.
func (h Handler) SetRegistrationPerfOptions(
	ctx context.Context,
	request SetRegistrationPerfOptionsRequestObject,
) (SetRegistrationPerfOptionsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return SetRegistrationPerfOptions401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if request.Body == nil {
		return SetRegistrationPerfOptionsdefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	// a missing field must not remove the preference
	if !request.Body.PerfOptions.Set {
		field := "perf_options"
		return SetRegistrationPerfOptions422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError([]profiles.Message{{
				Severity: profiles.SeverityError, Code: "required", Field: &field,
				Message: "give perf_options, or null to remove the preferred settings",
			}}),
		}, nil
	}

	var detail RegistrationDetail
	var msgs []profiles.Message
	save := func() error {
		return db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
			q := sqlc.New(tx)
			var saveErr error
			msgs, saveErr = savePerfOptionsTx(
				txCtx, q, request.Id, sess.UserID,
				briefing.SelectedPerfOptions((*briefing.PerfOptions)(request.Body.PerfOptions.Value)))
			if saveErr != nil || len(msgs) > 0 {
				return saveErr
			}
			detail, saveErr = loadOwnRegistration(txCtx, q, request.Id, sess.UserID)
			return saveErr
		})
	}
	err := save()
	// a new transaction locks the new type in order
	if errors.Is(err, errRegistrationMoved) {
		err = save()
	}
	switch {
	case errors.Is(err, errNotFound):
		return SetRegistrationPerfOptions404JSONResponse(statusError(http.StatusNotFound)), nil
	case err != nil:
		h.log().ErrorContext(ctx, "failed to save the preferred cruise settings", slog.Any(logging.KeyError, err))
		return SetRegistrationPerfOptionsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	case len(msgs) > 0:
		return SetRegistrationPerfOptions422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(msgs),
		}, nil
	}
	return SetRegistrationPerfOptions200JSONResponse(detail), nil
}

// savePerfOptionsTx stores the settings which the current type of the registration can take, else returns why not.
func savePerfOptionsTx(
	ctx context.Context,
	q *sqlc.Queries,
	regID, userID uuid.UUID,
	settings *briefing.PerfOptions,
) ([]profiles.Message, error) {
	reg, err := lockTypeAndRegistration(ctx, q, regID, userID)
	if err != nil {
		return nil, err
	}

	var raw []byte
	if settings != nil {
		rev, revErr := q.GetLatestAircraftTypeRevisionIncludingDeleted(
			ctx, sqlc.GetLatestAircraftTypeRevisionIncludingDeletedParams{TypeID: reg.TypeID, UserID: userID})
		if revErr != nil {
			return nil, fmt.Errorf("failed to load the aircraft type revision: %w", revErr)
		}
		var data profiles.AircraftTypeData
		if err = json.Unmarshal(rev.Data, &data); err != nil {
			return nil, fmt.Errorf("failed to decode aircraft type revision data: %w", err)
		}
		checked, msgs := briefing.CheckPerfOptions(*settings, data.CruiseProfiles)
		if len(msgs) > 0 {
			return msgs, nil
		}
		if raw, err = json.Marshal(checked); err != nil {
			return nil, fmt.Errorf("failed to encode the cruise settings: %w", err)
		}
	}
	if err = q.SetRegistrationPerfOptions(ctx, sqlc.SetRegistrationPerfOptionsParams{
		PreferredPerfOptions: raw, ID: regID, UserID: userID,
	}); err != nil {
		return nil, fmt.Errorf("failed to save the cruise settings: %w", err)
	}
	return nil, nil
}

// ConfirmRegistrationRevision confirms the named revision of a registration if it is the latest unverified revision.
// ctx: The request context.
// request: The registration identifier and revision number.
//
//nolint:dupl // each confirm answers with its own generated response types
func (h Handler) ConfirmRegistrationRevision(
	ctx context.Context,
	request ConfirmRegistrationRevisionRequestObject,
) (ConfirmRegistrationRevisionResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ConfirmRegistrationRevision401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	detail, err := confirmRevision(ctx, h.pool, request.Rev,
		func(txCtx context.Context, q *sqlc.Queries, revNo int32) (RegistrationDetail, error) {
			return confirmRegistrationRevisionTx(txCtx, q, request.Id, sess.UserID, revNo)
		})
	switch {
	case errors.Is(err, errNotFound):
		return ConfirmRegistrationRevision404JSONResponse(statusError(http.StatusNotFound)), nil
	case errors.Is(err, errRevisionNotConfirmable):
		return ConfirmRegistrationRevision409JSONResponse(
			codedError(http.StatusConflict, ErrorCodeRevisionNotConfirmable),
		), nil
	case err != nil:
		h.log().ErrorContext(ctx, "failed to confirm registration revision", slog.Any(logging.KeyError, err))
		return ConfirmRegistrationRevisiondefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return ConfirmRegistrationRevision200JSONResponse(detail), nil
}

// confirmRegistrationRevisionTx locks the registration as an update does, so that it cannot change or be deleted
// while its revision is confirmed.
func confirmRegistrationRevisionTx(
	ctx context.Context,
	q *sqlc.Queries,
	regID, userID uuid.UUID,
	revNo int32,
) (RegistrationDetail, error) {
	_, err := q.GetRegistrationByIDForNoKeyUpdate(ctx, sqlc.GetRegistrationByIDForNoKeyUpdateParams{
		ID:     regID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return RegistrationDetail{}, errNotFound
	}
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to lock registration for confirm: %w", err)
	}
	_, err = q.ConfirmRegistrationRevisionByRev(ctx, sqlc.ConfirmRegistrationRevisionByRevParams{
		ID:     regID,
		UserID: userID,
		RevNo:  revNo,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return RegistrationDetail{}, errRevisionNotConfirmable
	}
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to confirm the revision: %w", err)
	}
	return loadOwnRegistration(ctx, q, regID, userID)
}

func loadRegistrationDetail(
	ctx context.Context,
	q *sqlc.Queries,
	rv regView,
	userID uuid.UUID,
	isPreferred bool,
	msgs []profiles.Message,
) (RegistrationDetail, error) {
	revs, err := q.GetLatestRegistrationRevisions(ctx, sqlc.GetLatestRegistrationRevisionsParams{
		RegistrationID: rv.ID,
		UserID:         userID,
	})
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to list registration revisions: %w", err)
	}
	var lastConfirmed *sqlc.AppRegistrationRevision
	lcRow, lcErr := q.GetLastConfirmedRegistrationRevision(ctx, sqlc.GetLastConfirmedRegistrationRevisionParams{
		RegistrationID: rv.ID,
		UserID:         userID,
	})
	if lcErr == nil {
		lastConfirmed = &lcRow
	} else if !errors.Is(lcErr, pgx.ErrNoRows) {
		return RegistrationDetail{}, fmt.Errorf("failed to load last confirmed registration revision: %w", lcErr)
	}
	detail, err := buildRegistrationDetail(rv, revs, lastConfirmed, isPreferred, msgs)
	if err != nil {
		return RegistrationDetail{}, err
	}
	raw, err := q.GetRegistrationPerfOptions(ctx, sqlc.GetRegistrationPerfOptionsParams{ID: rv.ID, UserID: userID})
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to load the preferred cruise settings: %w", err)
	}
	settings, err := briefing.DecodePerfOptions(raw)
	if err != nil {
		return RegistrationDetail{}, err
	}
	detail.PreferredPerfOptions = (*PerfOptions)(settings)
	return detail, nil
}

func buildRegistrationDetail(
	rv regView,
	revs []sqlc.AppRegistrationRevision,
	lastConfirmed *sqlc.AppRegistrationRevision,
	isPreferred bool,
	msgs []profiles.Message,
) (RegistrationDetail, error) {
	detail := RegistrationDetail{
		Id:                    rv.ID,
		Registration:          rv.Registration,
		TypeId:                rv.TypeID,
		TypeCode:              rv.TypeCode,
		TypeName:              rv.TypeName,
		Active:                rv.Active,
		IsPreferred:           isPreferred,
		DiffFromPrevious:      []RevisionDiffItem{},
		DiffFromLastConfirmed: []RevisionDiffItem{},
		Messages:              toPlausibilityMessages(msgs),
	}
	if len(revs) == 0 {
		return RegistrationDetail{}, fmt.Errorf("registration has no revision: %w", errNotFound)
	}
	cur, err := mapRegistrationRevision(revs[0])
	if err != nil {
		return RegistrationDetail{}, err
	}
	detail.CurrentRevision = cur
	curSnap, _, err := profiles.RegistrationSnapshotJSON(
		revs[0].Registration,
		revs[0].TypeCode,
		revs[0].Active,
		revs[0].Data,
	)
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to build current registration snapshot: %w", err)
	}
	if len(revs) > 1 {
		prev, prevErr := mapRegistrationRevision(revs[1])
		if prevErr != nil {
			return RegistrationDetail{}, prevErr
		}
		detail.PreviousRevision = &prev
		prevSnap, _, snapErr := profiles.RegistrationSnapshotJSON(
			revs[1].Registration,
			revs[1].TypeCode,
			revs[1].Active,
			revs[1].Data,
		)
		if snapErr != nil {
			return RegistrationDetail{}, fmt.Errorf("failed to build previous registration snapshot: %w", snapErr)
		}
		diffs, diffErr := profiles.DiffJSON(prevSnap, curSnap)
		if diffErr != nil {
			return RegistrationDetail{}, fmt.Errorf("failed to diff registration revisions: %w", diffErr)
		}
		detail.DiffFromPrevious = toDiffItems(diffs)
	}
	if lastConfirmed != nil {
		lc, lcErr := mapRegistrationRevision(*lastConfirmed)
		if lcErr != nil {
			return RegistrationDetail{}, lcErr
		}
		detail.LastConfirmedRevision = &lc
		lcSnap, _, snapErr := profiles.RegistrationSnapshotJSON(
			lastConfirmed.Registration,
			lastConfirmed.TypeCode,
			lastConfirmed.Active,
			lastConfirmed.Data,
		)
		if snapErr != nil {
			return RegistrationDetail{}, fmt.Errorf(
				"failed to build last confirmed registration snapshot: %w",
				snapErr,
			)
		}
		lcDiffs, diffErr := profiles.DiffJSON(lcSnap, curSnap)
		if diffErr != nil {
			return RegistrationDetail{}, fmt.Errorf(
				"failed to diff against last confirmed registration revision: %w",
				diffErr,
			)
		}
		detail.DiffFromLastConfirmed = toDiffItems(lcDiffs)
	}
	return detail, nil
}

func mapRegistrationRevision(r sqlc.AppRegistrationRevision) (RegistrationRevision, error) {
	var data RegistrationData
	if len(r.Data) > 0 {
		if err := json.Unmarshal(r.Data, &data); err != nil {
			return RegistrationRevision{}, fmt.Errorf("failed to unmarshal registration revision data: %w", err)
		}
	}
	reg := r.Registration
	typeID := r.TypeID
	typeCode := r.TypeCode
	active := r.Active
	return RegistrationRevision{
		Id:           r.ID,
		RevNo:        int(r.RevNo),
		Registration: &reg,
		TypeId:       &typeID,
		TypeCode:     &typeCode,
		Active:       &active,
		Data:         data,
		DataHash:     r.DataHash,
		ImportId:     uuidPtrToOpenAPI(r.ImportID),
		Status:       RevisionStatus(r.Status),
		ConfirmedAt:  r.ConfirmedAt,
		CreatedAt:    r.CreatedAt,
	}, nil
}

func compareRegistrationDetail(a, b RegistrationDetail) int {
	if a.Active != b.Active {
		if a.Active {
			return -1
		}
		return 1
	}
	if a.Active && a.IsPreferred != b.IsPreferred {
		if a.IsPreferred {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Registration, b.Registration)
}

var errRegistrationMoved = errors.New("the registration moved to another type")

// lockTypeAndRegistration locks the type before the registration, the order of a save of either, so that no new
// revision of the type can lose a setting between its check and the write.
func lockTypeAndRegistration(
	ctx context.Context,
	q *sqlc.Queries,
	regID, userID uuid.UUID,
) (sqlc.GetRegistrationByIDForNoKeyUpdateRow, error) {
	var none sqlc.GetRegistrationByIDForNoKeyUpdateRow
	seen, err := q.GetRegistrationByID(ctx, sqlc.GetRegistrationByIDParams{ID: regID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return none, errNotFound
	}
	if err != nil {
		return none, fmt.Errorf("failed to load registration: %w", err)
	}
	// a deleted type takes no new revision, so it needs no lock
	_, err = q.GetAircraftTypeByIDForShare(ctx, sqlc.GetAircraftTypeByIDForShareParams{
		ID: seen.TypeID, UserID: userID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return none, fmt.Errorf("failed to lock aircraft type: %w", err)
	}
	reg, err := q.GetRegistrationByIDForNoKeyUpdate(ctx, sqlc.GetRegistrationByIDForNoKeyUpdateParams{
		ID: regID, UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return none, errNotFound
	}
	if err != nil {
		return none, fmt.Errorf("failed to lock registration: %w", err)
	}
	// moved to another type while waiting: do not lock that type out of order
	if reg.TypeID != seen.TypeID {
		return none, errRegistrationMoved
	}
	return reg, nil
}
