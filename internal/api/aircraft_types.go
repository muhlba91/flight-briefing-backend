package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

type aircraftTypeView struct {
	ID   uuid.UUID
	Code string
	Name string
}

// ListAircraftTypes lists all undeleted aircraft types belonging to the authenticated user.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) ListAircraftTypes(
	ctx context.Context,
	_ ListAircraftTypesRequestObject,
) (ListAircraftTypesResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ListAircraftTypes401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}

	var items []AircraftTypeDetail
	err := db.WithReadTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var loadErr error
		items, loadErr = loadAircraftTypeDetails(txCtx, sqlc.New(tx), sess.UserID)
		return loadErr
	})
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list aircraft types", slog.Any(logging.KeyError, err))
		return ListAircraftTypesdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return ListAircraftTypes200JSONResponse{Items: items}, nil
}

func loadAircraftTypeDetails(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) ([]AircraftTypeDetail, error) {
	types, err := q.ListAircraftTypes(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query aircraft types: %w", err)
	}

	// per-item revision queries are kept for simplicity given the small per-user aircraft type count
	items := make([]AircraftTypeDetail, 0, len(types))
	for _, t := range types {
		detail, loadErr := loadAircraftTypeDetail(ctx, q, aircraftTypeView{
			ID:   t.ID,
			Code: t.Code,
			Name: t.Name,
		}, userID, nil)
		if loadErr != nil {
			return nil, loadErr
		}
		items = append(items, detail)
	}
	return items, nil
}

// CreateAircraftType creates an aircraft type with an initial unverified revision.
// ctx: The request context.
// request: The aircraft type creation payload.
func (h Handler) CreateAircraftType(
	ctx context.Context,
	request CreateAircraftTypeRequestObject,
) (CreateAircraftTypeResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return CreateAircraftType401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if request.Body == nil {
		return CreateAircraftTypedefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	data := toProfileAircraftTypeData(request.Body.Data)
	var saved aircraftTypeSaveResult
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var saveErr error
		saved, saveErr = h.validateAndSaveAircraftTypeTx(
			txCtx,
			sqlc.New(tx),
			sess.UserID,
			nil,
			false,
			request.Body.Code,
			request.Body.Name,
			data,
			nil,
			nil,
		)
		return saveErr
	})
	if err != nil {
		if conflict, isConflict := conflictError(err); isConflict {
			return CreateAircraftType409JSONResponse(conflict), nil
		}
		h.log().ErrorContext(ctx, "failed to create aircraft type", slog.Any(logging.KeyError, err))
		return CreateAircraftTypedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	if profiles.HasErrors(saved.messages) {
		return CreateAircraftType422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(saved.messages),
		}, nil
	}
	return CreateAircraftType201JSONResponse(saved.detail), nil
}

// GetAircraftType returns a single undeleted aircraft type owned by the authenticated user.
// ctx: The request context.
// request: The aircraft type identifier.
func (h Handler) GetAircraftType(
	ctx context.Context,
	request GetAircraftTypeRequestObject,
) (GetAircraftTypeResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetAircraftType401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	var detail AircraftTypeDetail
	err := db.WithReadTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		typeRow, rowErr := q.GetAircraftTypeByID(txCtx, sqlc.GetAircraftTypeByIDParams{
			ID:     request.Id,
			UserID: sess.UserID,
		})
		if errors.Is(rowErr, pgx.ErrNoRows) {
			return errNotFound
		}
		if rowErr != nil {
			return fmt.Errorf("failed to fetch aircraft type: %w", rowErr)
		}
		var loadErr error
		detail, loadErr = loadAircraftTypeDetail(txCtx, q, aircraftTypeView{
			ID:   typeRow.ID,
			Code: typeRow.Code,
			Name: typeRow.Name,
		}, sess.UserID, nil)
		return loadErr
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			return GetAircraftType404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to load aircraft type detail", slog.Any(logging.KeyError, err))
		return GetAircraftTypedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return GetAircraftType200JSONResponse(detail), nil
}

// UpdateAircraftType updates an aircraft type by appending a new unverified revision with optimistic locking.
// ctx: The request context.
// request: The aircraft type identifier and updated payload.
func (h Handler) UpdateAircraftType(
	ctx context.Context,
	request UpdateAircraftTypeRequestObject,
) (UpdateAircraftTypeResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return UpdateAircraftType401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if request.Body == nil {
		return UpdateAircraftTypedefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	data := toProfileAircraftTypeData(request.Body.Data)
	targetID := request.Id
	baseRev := request.Body.BaseRevNo
	var saved aircraftTypeSaveResult
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var saveErr error
		saved, saveErr = h.validateAndSaveAircraftTypeTx(
			txCtx,
			sqlc.New(tx),
			sess.UserID,
			&targetID,
			false,
			request.Body.Code,
			request.Body.Name,
			data,
			&baseRev,
			nil,
		)
		return saveErr
	})
	if err != nil {
		if errors.Is(err, errNotFound) || errors.Is(err, pgx.ErrNoRows) {
			return UpdateAircraftType404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		if conflict, isConflict := conflictError(err); isConflict {
			return UpdateAircraftType409JSONResponse(conflict), nil
		}
		h.log().ErrorContext(ctx, "failed to update aircraft type", slog.Any(logging.KeyError, err))
		return UpdateAircraftTypedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	if profiles.HasErrors(saved.messages) {
		return UpdateAircraftType422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(saved.messages),
		}, nil
	}
	return UpdateAircraftType200JSONResponse(saved.detail), nil
}

// DeleteAircraftType hard-deletes an unused type or soft-deletes a type referenced by flights.
// ctx: The request context.
// request: The aircraft type identifier.
func (h Handler) DeleteAircraftType(
	ctx context.Context,
	request DeleteAircraftTypeRequestObject,
) (DeleteAircraftTypeResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return DeleteAircraftType401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}

	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		return deleteAircraftTypeTx(txCtx, sqlc.New(tx), request.Id, sess.UserID)
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			return DeleteAircraftType404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		var conflictErr *aircraftTypeDeleteConflictError
		if errors.As(err, &conflictErr) {
			return DeleteAircraftType409JSONResponse{
				AircraftTypeDeleteConflictResponseJSONResponse: AircraftTypeDeleteConflictResponseJSONResponse{
					Message:       http.StatusText(http.StatusConflict),
					Code:          new(ErrorCodeAircraftTypeInUse),
					Registrations: conflictErr.registrations,
				},
			}, nil
		}
		h.log().ErrorContext(ctx, "failed to delete aircraft type", slog.Any(logging.KeyError, err))
		return DeleteAircraftTypedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return DeleteAircraftType204Response{}, nil
}

func deleteAircraftTypeTx(ctx context.Context, q *sqlc.Queries, typeID uuid.UUID, userID uuid.UUID) error {
	if _, err := q.GetAircraftTypeByIDForUpdate(ctx, sqlc.GetAircraftTypeByIDForUpdateParams{
		ID:     typeID,
		UserID: userID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		return fmt.Errorf("failed to lock aircraft type for delete: %w", err)
	}

	activeRegs, err := q.ListActiveRegistrationsByType(ctx, sqlc.ListActiveRegistrationsByTypeParams{
		TypeID: typeID,
		UserID: userID,
	})
	if err != nil {
		return fmt.Errorf("failed to list active registrations for type: %w", err)
	}
	if len(activeRegs) > 0 {
		return &aircraftTypeDeleteConflictError{registrations: activeRegs}
	}

	flightCount, err := q.CountFlightsByAircraftType(ctx, sqlc.CountFlightsByAircraftTypeParams{
		UserID: userID,
		TypeID: typeID,
	})
	if err != nil {
		return fmt.Errorf("failed to count flights for aircraft type: %w", err)
	}

	totalRegCount, err := q.CountAllRegistrationsByType(ctx, sqlc.CountAllRegistrationsByTypeParams{
		TypeID: typeID,
		UserID: userID,
	})
	if err != nil {
		return fmt.Errorf("failed to count registrations for aircraft type: %w", err)
	}

	if flightCount > 0 || totalRegCount > 0 {
		if _, delErr := q.SoftDeleteAircraftType(ctx, sqlc.SoftDeleteAircraftTypeParams{
			ID:     typeID,
			UserID: userID,
		}); delErr != nil {
			return fmt.Errorf("failed to soft-delete aircraft type: %w", delErr)
		}
		return nil
	}

	if _, delErr := q.HardDeleteAircraftType(ctx, sqlc.HardDeleteAircraftTypeParams{
		ID:     typeID,
		UserID: userID,
	}); delErr != nil {
		return fmt.Errorf("failed to hard-delete aircraft type: %w", delErr)
	}
	return nil
}

// ConfirmAircraftTypeRevision confirms the named revision of an aircraft type if it is the latest unverified revision.
// ctx: The request context.
// request: The aircraft type identifier and revision number.
//
//nolint:dupl // each confirm answers with its own generated response types
func (h Handler) ConfirmAircraftTypeRevision(
	ctx context.Context,
	request ConfirmAircraftTypeRevisionRequestObject,
) (ConfirmAircraftTypeRevisionResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ConfirmAircraftTypeRevision401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	detail, err := confirmRevision(ctx, h.pool, request.Rev,
		func(txCtx context.Context, q *sqlc.Queries, revNo int32) (AircraftTypeDetail, error) {
			return confirmAircraftTypeRevisionTx(txCtx, q, request.Id, sess.UserID, revNo)
		})
	switch {
	case errors.Is(err, errNotFound):
		return ConfirmAircraftTypeRevision404JSONResponse(statusError(http.StatusNotFound)), nil
	case errors.Is(err, errRevisionNotConfirmable):
		return ConfirmAircraftTypeRevision409JSONResponse(
			codedError(http.StatusConflict, ErrorCodeRevisionNotConfirmable),
		), nil
	case err != nil:
		h.log().ErrorContext(ctx, "failed to confirm aircraft type revision", slog.Any(logging.KeyError, err))
		return ConfirmAircraftTypeRevisiondefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return ConfirmAircraftTypeRevision200JSONResponse(detail), nil
}

// confirmAircraftTypeRevisionTx locks the type as an update does, so that no update can compute its raise-only
// fuel values while the confirmation which raises them is open.
func confirmAircraftTypeRevisionTx(
	ctx context.Context,
	q *sqlc.Queries,
	typeID, userID uuid.UUID,
	revNo int32,
) (AircraftTypeDetail, error) {
	typeRow, err := q.GetAircraftTypeByIDForNoKeyUpdate(ctx, sqlc.GetAircraftTypeByIDForNoKeyUpdateParams{
		ID:     typeID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AircraftTypeDetail{}, errNotFound
	}
	if err != nil {
		return AircraftTypeDetail{}, fmt.Errorf("failed to lock aircraft type for confirm: %w", err)
	}
	_, err = q.ConfirmAircraftTypeRevisionByRev(ctx, sqlc.ConfirmAircraftTypeRevisionByRevParams{
		ID:     typeID,
		UserID: userID,
		RevNo:  revNo,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AircraftTypeDetail{}, errRevisionNotConfirmable
	}
	if err != nil {
		return AircraftTypeDetail{}, fmt.Errorf("failed to confirm the revision: %w", err)
	}
	return loadAircraftTypeDetail(ctx, q, aircraftTypeView{
		ID:   typeRow.ID,
		Code: typeRow.Code,
		Name: typeRow.Name,
	}, userID, nil)
}

func loadParentTypeAndMTOW(
	ctx context.Context,
	q *sqlc.Queries,
	typeID uuid.UUID,
	userID uuid.UUID,
) (aircraftTypeView, float64, bool, error) {
	typeRow, err := q.GetAircraftTypeByIDForShare(ctx, sqlc.GetAircraftTypeByIDForShareParams{
		ID:     typeID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return aircraftTypeView{}, 0, false, nil
		}
		return aircraftTypeView{}, 0, false, fmt.Errorf("failed to load parent aircraft type: %w", err)
	}
	mtow, found, err := loadParentTypeMTOW(ctx, q, typeRow.ID, userID)
	if err != nil || !found {
		return aircraftTypeView{}, 0, false, err
	}
	return aircraftTypeView{ID: typeRow.ID, Code: typeRow.Code, Name: typeRow.Name}, mtow, true, nil
}

func loadParentTypeAndMTOWByCode(
	ctx context.Context,
	q *sqlc.Queries,
	code string,
	userID uuid.UUID,
) (aircraftTypeView, float64, bool, error) {
	typeRow, err := q.GetAircraftTypeByCodeForShare(ctx, sqlc.GetAircraftTypeByCodeForShareParams{
		Code:   code,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return aircraftTypeView{}, 0, false, nil
		}
		return aircraftTypeView{}, 0, false, fmt.Errorf("failed to load parent aircraft type by code: %w", err)
	}
	mtow, found, err := loadParentTypeMTOW(ctx, q, typeRow.ID, userID)
	if err != nil || !found {
		return aircraftTypeView{}, 0, false, err
	}
	return aircraftTypeView{ID: typeRow.ID, Code: typeRow.Code, Name: typeRow.Name}, mtow, true, nil
}

func loadParentTypeMTOW(
	ctx context.Context,
	q *sqlc.Queries,
	typeID uuid.UUID,
	userID uuid.UUID,
) (float64, bool, error) {
	revs, err := q.GetLatestAircraftTypeRevisions(ctx, sqlc.GetLatestAircraftTypeRevisionsParams{
		TypeID: typeID,
		UserID: userID,
	})
	if err != nil {
		return 0, false, fmt.Errorf("failed to load parent aircraft type revisions: %w", err)
	}
	if len(revs) == 0 {
		// answered like a missing type, as GetAircraftType does
		return 0, false, nil
	}
	mtow, _ := profiles.ExtractMTOWFromJSON(revs[0].Data)
	return mtow, true, nil
}

func loadAircraftTypeDetail(
	ctx context.Context,
	q *sqlc.Queries,
	t aircraftTypeView,
	userID uuid.UUID,
	msgs []profiles.Message,
) (AircraftTypeDetail, error) {
	revs, err := q.GetLatestAircraftTypeRevisions(ctx, sqlc.GetLatestAircraftTypeRevisionsParams{
		TypeID: t.ID,
		UserID: userID,
	})
	if err != nil {
		return AircraftTypeDetail{}, fmt.Errorf("failed to list aircraft type revisions: %w", err)
	}
	var lastConfirmed *sqlc.AppAircraftTypeRevision
	lcRow, lcErr := q.GetLastConfirmedAircraftTypeRevision(ctx, sqlc.GetLastConfirmedAircraftTypeRevisionParams{
		TypeID: t.ID,
		UserID: userID,
	})
	if lcErr == nil {
		lastConfirmed = &lcRow
	} else if !errors.Is(lcErr, pgx.ErrNoRows) {
		return AircraftTypeDetail{}, fmt.Errorf("failed to load last confirmed aircraft type revision: %w", lcErr)
	}
	return buildAircraftTypeDetail(t, revs, lastConfirmed, msgs)
}

func buildAircraftTypeDetail(
	t aircraftTypeView,
	revs []sqlc.AppAircraftTypeRevision,
	lastConfirmed *sqlc.AppAircraftTypeRevision,
	msgs []profiles.Message,
) (AircraftTypeDetail, error) {
	detail := AircraftTypeDetail{
		Id:                    t.ID,
		Code:                  t.Code,
		Name:                  t.Name,
		DiffFromPrevious:      []RevisionDiffItem{},
		DiffFromLastConfirmed: []RevisionDiffItem{},
		Messages:              toPlausibilityMessages(msgs),
	}
	if len(revs) == 0 {
		return AircraftTypeDetail{}, fmt.Errorf("aircraft type has no revision: %w", errNotFound)
	}
	cur, err := mapAircraftTypeRevision(revs[0])
	if err != nil {
		return AircraftTypeDetail{}, err
	}
	detail.CurrentRevision = cur
	curSnap, _, err := profiles.AircraftTypeSnapshotJSON(revs[0].Code, revs[0].Name, revs[0].Data)
	if err != nil {
		return AircraftTypeDetail{}, fmt.Errorf("failed to build current aircraft type snapshot: %w", err)
	}
	if len(revs) > 1 {
		prev, prevErr := mapAircraftTypeRevision(revs[1])
		if prevErr != nil {
			return AircraftTypeDetail{}, prevErr
		}
		detail.PreviousRevision = &prev
		prevSnap, _, snapErr := profiles.AircraftTypeSnapshotJSON(revs[1].Code, revs[1].Name, revs[1].Data)
		if snapErr != nil {
			return AircraftTypeDetail{}, fmt.Errorf("failed to build previous aircraft type snapshot: %w", snapErr)
		}
		diffs, diffErr := profiles.DiffJSON(prevSnap, curSnap)
		if diffErr != nil {
			return AircraftTypeDetail{}, fmt.Errorf("failed to diff aircraft type revisions: %w", diffErr)
		}
		detail.DiffFromPrevious = toDiffItems(diffs)
	}
	if lastConfirmed != nil {
		lc, lcErr := mapAircraftTypeRevision(*lastConfirmed)
		if lcErr != nil {
			return AircraftTypeDetail{}, lcErr
		}
		detail.LastConfirmedRevision = &lc
		lcSnap, _, snapErr := profiles.AircraftTypeSnapshotJSON(
			lastConfirmed.Code,
			lastConfirmed.Name,
			lastConfirmed.Data,
		)
		if snapErr != nil {
			return AircraftTypeDetail{}, fmt.Errorf(
				"failed to build last confirmed aircraft type snapshot: %w",
				snapErr,
			)
		}
		lcDiffs, diffErr := profiles.DiffJSON(lcSnap, curSnap)
		if diffErr != nil {
			return AircraftTypeDetail{}, fmt.Errorf(
				"failed to diff against last confirmed aircraft type revision: %w",
				diffErr,
			)
		}
		detail.DiffFromLastConfirmed = toDiffItems(lcDiffs)
	}
	return detail, nil
}

func mapAircraftTypeRevision(r sqlc.AppAircraftTypeRevision) (AircraftTypeRevision, error) {
	var data AircraftTypeData
	if len(r.Data) > 0 {
		if err := json.Unmarshal(r.Data, &data); err != nil {
			return AircraftTypeRevision{}, fmt.Errorf("failed to unmarshal aircraft type revision data: %w", err)
		}
	}
	code := r.Code
	name := r.Name
	return AircraftTypeRevision{
		Id:          r.ID,
		RevNo:       int(r.RevNo),
		Code:        &code,
		Name:        &name,
		Data:        data,
		DataHash:    r.DataHash,
		ImportId:    uuidPtrToOpenAPI(r.ImportID),
		Status:      RevisionStatus(r.Status),
		ConfirmedAt: r.ConfirmedAt,
		CreatedAt:   r.CreatedAt,
	}, nil
}
