package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

	q := sqlc.New(h.pool)
	settingsRow, err := loadSettingsOrEnsure(ctx, q, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load settings for registrations", slog.Any(logging.KeyError, err))
		return ListRegistrationsdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	regRows, err := q.ListRegistrations(ctx, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list registrations", slog.Any(logging.KeyError, err))
		return ListRegistrationsdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	lastUsed, err := q.GetLastUsedActiveRegistration(ctx, sess.UserID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		h.log().ErrorContext(ctx, "failed to load last used registration", slog.Any(logging.KeyError, err))
		return ListRegistrationsdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	// per-item revision queries are kept for simplicity given the small per-user registration count
	items := make([]RegistrationDetail, 0, len(regRows))
	for _, r := range regRows {
		isPref := settingsRow.PreferredRegistrationID != nil && *settingsRow.PreferredRegistrationID == r.ID
		detail, loadErr := loadRegistrationDetail(ctx, q, regView{
			ID:           r.ID,
			Registration: r.Registration,
			TypeID:       r.TypeID,
			TypeCode:     r.TypeCode,
			TypeName:     r.TypeName,
			Active:       r.Active,
		}, sess.UserID, isPref, nil)
		if loadErr != nil {
			h.log().ErrorContext(ctx, "failed to load registration revisions", slog.Any(logging.KeyError, loadErr))
			return ListRegistrationsdefaultJSONResponse{
				Body:       statusError(http.StatusInternalServerError),
				StatusCode: http.StatusInternalServerError,
			}, nil
		}
		items = append(items, detail)
	}

	// sort active preferred first, then active alphabetical, then inactive alphabetical
	slices.SortStableFunc(items, compareRegistrationDetail)

	resolvedID, source, prefInactive := resolvePreferredAircraft(
		settingsRow.PreferredRegistrationID,
		regRows,
		lastUsed,
	)
	return ListRegistrations200JSONResponse{
		Items:                   items,
		PreferredRegistrationId: uuidPtrToOpenAPI(settingsRow.PreferredRegistrationID),
		ResolvedRegistrationId:  uuidPtrToOpenAPI(resolvedID),
		ResolutionSource:        source,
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
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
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

	q := sqlc.New(h.pool)
	row, err := q.GetRegistrationByID(ctx, sqlc.GetRegistrationByIDParams{
		ID:     request.Id,
		UserID: sess.UserID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GetRegistration404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to fetch registration", slog.Any(logging.KeyError, err))
		return GetRegistrationdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	settingsRow, err := loadSettingsOrEnsure(ctx, q, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load settings for registration", slog.Any(logging.KeyError, err))
		return GetRegistrationdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	isPref := settingsRow.PreferredRegistrationID != nil && *settingsRow.PreferredRegistrationID == row.ID
	detail, err := loadRegistrationDetail(ctx, q, regView{
		ID:           row.ID,
		Registration: row.Registration,
		TypeID:       row.TypeID,
		TypeCode:     row.TypeCode,
		TypeName:     row.TypeName,
		Active:       row.Active,
	}, sess.UserID, isPref, nil)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load registration detail", slog.Any(logging.KeyError, err))
		return GetRegistrationdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return GetRegistration200JSONResponse(detail), nil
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
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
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
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return DeleteRegistration204Response{}, nil
}

// ConfirmRegistrationRevision confirms the named revision of a registration if it is the latest unverified revision.
// ctx: The request context.
// request: The registration identifier and revision number.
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
	if request.Rev < 1 || request.Rev > math.MaxInt32 {
		return ConfirmRegistrationRevision409JSONResponse(
			codedError(http.StatusConflict, ErrorCodeRevisionNotConfirmable),
		), nil
	}

	q := sqlc.New(h.pool)
	regRow, err := q.GetRegistrationByID(ctx, sqlc.GetRegistrationByIDParams{
		ID:     request.Id,
		UserID: sess.UserID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ConfirmRegistrationRevision404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to fetch registration for confirm", slog.Any(logging.KeyError, err))
		return ConfirmRegistrationRevisiondefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	revNo := int32(request.Rev)
	if _, err = q.ConfirmRegistrationRevisionByRev(ctx, sqlc.ConfirmRegistrationRevisionByRevParams{
		ID:     request.Id,
		UserID: sess.UserID,
		RevNo:  revNo,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ConfirmRegistrationRevision409JSONResponse(
				codedError(http.StatusConflict, ErrorCodeRevisionNotConfirmable),
			), nil
		}
		h.log().ErrorContext(ctx, "failed to confirm registration revision", slog.Any(logging.KeyError, err))
		return ConfirmRegistrationRevisiondefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	settingsRow, err := loadSettingsOrEnsure(ctx, q, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load settings for confirm", slog.Any(logging.KeyError, err))
		return ConfirmRegistrationRevisiondefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	isPref := settingsRow.PreferredRegistrationID != nil && *settingsRow.PreferredRegistrationID == regRow.ID
	detail, err := loadRegistrationDetail(ctx, q, regView{
		ID:           regRow.ID,
		Registration: regRow.Registration,
		TypeID:       regRow.TypeID,
		TypeCode:     regRow.TypeCode,
		TypeName:     regRow.TypeName,
		Active:       regRow.Active,
	}, sess.UserID, isPref, nil)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load confirmed registration", slog.Any(logging.KeyError, err))
		return ConfirmRegistrationRevisiondefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return ConfirmRegistrationRevision200JSONResponse(detail), nil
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
	return buildRegistrationDetail(rv, revs, lastConfirmed, isPreferred, msgs)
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
		return detail, nil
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

func resolvePreferredAircraft(
	preferredID *uuid.UUID,
	regs []sqlc.ListRegistrationsRow,
	lastUsed *uuid.UUID,
) (*uuid.UUID, AircraftResolutionSource, bool) {
	if preferredID != nil {
		for _, r := range regs {
			if r.ID == *preferredID && r.Active {
				id := r.ID
				return &id, Preferred, false
			}
		}
		if lastUsed != nil {
			id := *lastUsed
			return &id, LastUsed, true
		}
		return nil, None, true
	}
	if lastUsed != nil {
		id := *lastUsed
		return &id, LastUsed, false
	}
	return nil, None, false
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
