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

// GetPilotProfile returns the active pilot profile revision, seeding revision 1 if absent.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) GetPilotProfile(
	ctx context.Context,
	_ GetPilotProfileRequestObject,
) (GetPilotProfileResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetPilotProfile401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	q := sqlc.New(h.pool)
	row, err := q.GetLatestPilotProfileRevision(ctx, sess.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = h.ensureDefaultPilotRevision(ctx, sess.UserID)
	}
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load pilot profile", slog.Any(logging.KeyError, err))
		return GetPilotProfiledefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	resp, err := mapPilotProfileRow(row, nil)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to decode pilot profile", slog.Any(logging.KeyError, err))
		return GetPilotProfiledefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return GetPilotProfile200JSONResponse(resp), nil
}

// PutPilotProfile validates and appends a new pilot profile revision using optimistic locking.
// ctx: The request context.
// request: The pilot profile payload with base_rev_no.
func (h Handler) PutPilotProfile(
	ctx context.Context,
	request PutPilotProfileRequestObject,
) (PutPilotProfileResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return PutPilotProfile401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}
	if request.Body == nil {
		return PutPilotProfiledefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	data := profiles.PilotData{
		HomeBase:          request.Body.HomeBase,
		NightVFRPrivilege: request.Body.NightVfrPrivilege,
	}
	baseRev := request.Body.BaseRevNo

	var saved pilotSaveResult
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var saveErr error
		saved, saveErr = h.validateAndSavePilotTx(txCtx, sqlc.New(tx), sess.UserID, data, &baseRev, nil, nil)
		return saveErr
	})
	if err != nil {
		if errors.Is(err, errStaleRevision) || isPGUniqueViolation(err) {
			return PutPilotProfile409JSONResponse(statusError(http.StatusConflict)), nil
		}
		h.log().ErrorContext(ctx, "failed to save pilot profile", slog.Any(logging.KeyError, err))
		return PutPilotProfiledefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	if profiles.HasErrors(saved.messages) {
		return PutPilotProfile422JSONResponse{ValidationErrorResponseJSONResponse: validationError(saved.messages)}, nil
	}

	resp, err := mapPilotProfileRow(saved.row, saved.messages)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to decode created pilot profile", slog.Any(logging.KeyError, err))
		return PutPilotProfiledefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return PutPilotProfile200JSONResponse(resp), nil
}

// GetPersonalMinima returns the active and previous personal minima revisions with a computed field diff.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) GetPersonalMinima(
	ctx context.Context,
	_ GetPersonalMinimaRequestObject,
) (GetPersonalMinimaResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetPersonalMinima401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}

	q := sqlc.New(h.pool)
	rows, err := q.GetLatestPersonalMinimaRevisions(ctx, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load personal minima", slog.Any(logging.KeyError, err))
		return GetPersonalMinimadefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	if len(rows) == 0 {
		rows, err = h.ensureDefaultMinimaRevisions(ctx, sess.UserID)
		if err != nil {
			h.log().ErrorContext(ctx, "failed to seed default personal minima", slog.Any(logging.KeyError, err))
			return GetPersonalMinimadefaultJSONResponse{
				Body:       statusError(http.StatusInternalServerError),
				StatusCode: http.StatusInternalServerError,
			}, nil
		}
	}

	resp, err := mapPersonalMinimaResponse(rows, nil)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to decode personal minima", slog.Any(logging.KeyError, err))
		return GetPersonalMinimadefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return GetPersonalMinima200JSONResponse(resp), nil
}

// PutPersonalMinima validates personal minima against RED boundaries and raise-only floors, then appends a revision.
// ctx: The request context.
// request: The personal minima payload with base_rev_no.
func (h Handler) PutPersonalMinima(
	ctx context.Context,
	request PutPersonalMinimaRequestObject,
) (PutPersonalMinimaResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return PutPersonalMinima401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if request.Body == nil {
		return PutPersonalMinimadefaultJSONResponse{
			Body:       statusError(http.StatusBadRequest),
			StatusCode: http.StatusBadRequest,
		}, nil
	}

	data := toProfileMinimaData(PersonalMinimaData{
		PersonalMinima: request.Body.PersonalMinima,
		FuelMargins:    request.Body.FuelMargins,
	})
	baseRev := request.Body.BaseRevNo

	var saved minimaSaveResult
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var saveErr error
		saved, saveErr = h.validateAndSaveMinimaTx(txCtx, sqlc.New(tx), sess.UserID, data, &baseRev, nil)
		return saveErr
	})
	if err != nil {
		if errors.Is(err, errStaleRevision) || isPGUniqueViolation(err) {
			return PutPersonalMinima409JSONResponse(statusError(http.StatusConflict)), nil
		}
		h.log().ErrorContext(ctx, "failed to save personal minima", slog.Any(logging.KeyError, err))
		return PutPersonalMinimadefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	if profiles.HasErrors(saved.messages) {
		return PutPersonalMinima422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(saved.messages),
		}, nil
	}
	return PutPersonalMinima200JSONResponse(saved.resp), nil
}

func (h Handler) ensureDefaultPilotRevision(
	ctx context.Context,
	userID uuid.UUID,
) (sqlc.AppPilotProfileRevision, error) {
	var row sqlc.AppPilotProfileRevision
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, lockErr := q.LockUserForUpdate(txCtx, userID); lockErr != nil {
			return fmt.Errorf("failed to lock user for default pilot seed: %w", lockErr)
		}
		existing, getErr := q.GetLatestPilotProfileRevision(txCtx, userID)
		if getErr == nil {
			row = existing
			return nil
		}
		if !errors.Is(getErr, pgx.ErrNoRows) {
			return fmt.Errorf("failed to re-check pilot profile: %w", getErr)
		}
		created, createErr := createDefaultPilotRevision(txCtx, q, userID)
		if createErr != nil {
			return createErr
		}
		row = created
		return nil
	})
	return row, err
}

func (h Handler) ensureDefaultMinimaRevisions(
	ctx context.Context,
	userID uuid.UUID,
) ([]sqlc.AppPersonalMinimaRevision, error) {
	var rows []sqlc.AppPersonalMinimaRevision
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, lockErr := q.LockUserForUpdate(txCtx, userID); lockErr != nil {
			return fmt.Errorf("failed to lock user for default minima seed: %w", lockErr)
		}
		existing, getErr := q.GetLatestPersonalMinimaRevisions(txCtx, userID)
		if getErr != nil {
			return fmt.Errorf("failed to re-check personal minima: %w", getErr)
		}
		if len(existing) > 0 {
			rows = existing
			return nil
		}
		seeded, createErr := createDefaultMinimaRevision(txCtx, q, userID)
		if createErr != nil {
			return createErr
		}
		rows = []sqlc.AppPersonalMinimaRevision{seeded}
		return nil
	})
	return rows, err
}

func createDefaultPilotRevision(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
) (sqlc.AppPilotProfileRevision, error) {
	raw, hash, err := profiles.CanonicalJSON(profiles.DefaultPilotData())
	if err != nil {
		return sqlc.AppPilotProfileRevision{}, fmt.Errorf("failed to encode default pilot profile: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return sqlc.AppPilotProfileRevision{}, fmt.Errorf("failed to generate default pilot revision id: %w", err)
	}
	row, err := q.CreatePilotProfileRevision(ctx, sqlc.CreatePilotProfileRevisionParams{
		ID:       id,
		UserID:   userID,
		Data:     raw,
		DataHash: hash,
	})
	if err != nil {
		return sqlc.AppPilotProfileRevision{}, fmt.Errorf("failed to seed default pilot revision: %w", err)
	}
	return row, nil
}

func createDefaultMinimaRevision(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
) (sqlc.AppPersonalMinimaRevision, error) {
	raw, hash, err := profiles.CanonicalJSON(profiles.DefaultPersonalMinima())
	if err != nil {
		return sqlc.AppPersonalMinimaRevision{}, fmt.Errorf("failed to encode default personal minima: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return sqlc.AppPersonalMinimaRevision{}, fmt.Errorf("failed to generate default minima revision id: %w", err)
	}
	row, err := q.CreatePersonalMinimaRevision(ctx, sqlc.CreatePersonalMinimaRevisionParams{
		ID:       id,
		UserID:   userID,
		Data:     raw,
		DataHash: hash,
	})
	if err != nil {
		return sqlc.AppPersonalMinimaRevision{}, fmt.Errorf("failed to seed default minima revision: %w", err)
	}
	return row, nil
}

func mapPilotProfileRow(row sqlc.AppPilotProfileRevision, msgs []profiles.Message) (PilotProfileResponse, error) {
	var data PilotProfileData
	if err := json.Unmarshal(row.Data, &data); err != nil {
		return PilotProfileResponse{}, fmt.Errorf("failed to unmarshal pilot profile data: %w", err)
	}
	return PilotProfileResponse{
		Id:        row.ID,
		RevNo:     int(row.RevNo),
		Data:      data,
		DataHash:  row.DataHash,
		ImportId:  uuidPtrToOpenAPI(row.ImportID),
		CreatedAt: row.CreatedAt,
		Messages:  toPlausibilityMessages(msgs),
	}, nil
}

func mapPersonalMinimaRevision(row sqlc.AppPersonalMinimaRevision) (PersonalMinimaRevision, error) {
	var data PersonalMinimaData
	if err := json.Unmarshal(row.Data, &data); err != nil {
		return PersonalMinimaRevision{}, fmt.Errorf("failed to unmarshal personal minima data: %w", err)
	}
	return PersonalMinimaRevision{
		Id:        row.ID,
		RevNo:     int(row.RevNo),
		Data:      data,
		DataHash:  row.DataHash,
		ImportId:  uuidPtrToOpenAPI(row.ImportID),
		CreatedAt: row.CreatedAt,
	}, nil
}

func mapPersonalMinimaResponse(
	rows []sqlc.AppPersonalMinimaRevision,
	msgs []profiles.Message,
) (PersonalMinimaResponse, error) {
	current, err := mapPersonalMinimaRevision(rows[0])
	if err != nil {
		return PersonalMinimaResponse{}, err
	}
	resp := PersonalMinimaResponse{
		Current:          current,
		DiffFromPrevious: []RevisionDiffItem{},
		Messages:         toPlausibilityMessages(msgs),
	}
	if len(rows) > 1 {
		prev, prevErr := mapPersonalMinimaRevision(rows[1])
		if prevErr != nil {
			return PersonalMinimaResponse{}, prevErr
		}
		resp.Previous = &prev
		diffs, diffErr := profiles.DiffJSON(rows[1].Data, rows[0].Data)
		if diffErr != nil {
			return PersonalMinimaResponse{}, fmt.Errorf("failed to diff personal minima revisions: %w", diffErr)
		}
		resp.DiffFromPrevious = toDiffItems(diffs)
	}
	return resp, nil
}

func toProfileMinimaData(in PersonalMinimaData) profiles.PersonalMinimaData {
	return profiles.PersonalMinimaData{
		PersonalMinima: profiles.PersonalMinimaThresholds{
			CeilingAALGreenMinFt:        in.PersonalMinima.CeilingAalGreenMinFt,
			VisibilityGreenMinKm:        in.PersonalMinima.VisibilityGreenMinKm,
			CrosswindGreenMaxKt:         in.PersonalMinima.CrosswindGreenMaxKt,
			TailwindGreenMaxKt:          in.PersonalMinima.TailwindGreenMaxKt,
			SurfaceWindGreenMaxKt:       in.PersonalMinima.SurfaceWindGreenMaxKt,
			GustSpreadGreenMaxKt:        in.PersonalMinima.GustSpreadGreenMaxKt,
			TempDewpointSpreadGreenMinC: in.PersonalMinima.TempDewpointSpreadGreenMinC,
			HeadwindEnrouteGreenMaxKt:   in.PersonalMinima.HeadwindEnrouteGreenMaxKt,
			CloudClearanceMarginFt:      in.PersonalMinima.CloudClearanceMarginFt,
		},
		FuelMargins: profiles.FuelMargins{
			ContingencyPct:  in.FuelMargins.ContingencyPct,
			ExtraMarginMin:  in.FuelMargins.ExtraMarginMin,
			FinalReserveMin: in.FuelMargins.FinalReserveMin,
		},
	}
}
