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

type importValidationRejectedError struct {
	messages []profiles.Message
}

func (e *importValidationRejectedError) Error() string {
	return "import validation rejected"
}

// CreateImport validates a YAML or JSON document, logs app.import and appends a revision via the shared save path.
// ctx: The request context.
// request: The import kind and raw document text.
func (h Handler) CreateImport(
	ctx context.Context,
	request CreateImportRequestObject,
) (CreateImportResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return CreateImport401JSONResponse(statusError(http.StatusUnauthorized)), nil
	}
	if request.Body == nil || !request.Body.Kind.Valid() {
		return CreateImport400JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusBadRequest)}, nil
	}

	fileSHA := profiles.SHA256Hex([]byte(request.Body.Document))
	parsed, msgs := profiles.ParseImportDocument(string(request.Body.Kind), request.Body.Document)
	if parsed == nil || profiles.HasErrors(msgs) {
		return h.recordRejectedImport(ctx, sqlc.New(h.pool), sess.UserID, request.Body.Kind, fileSHA, msgs)
	}

	return h.commitImport(ctx, sess.UserID, request.Body.Kind, fileSHA, parsed)
}

func (h Handler) recordRejectedImport(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	kind ImportKind,
	fileSHA string,
	msgs []profiles.Message,
) (CreateImportResponseObject, error) {
	importID, err := uuid.NewV7()
	if err != nil {
		h.log().ErrorContext(ctx, "failed to generate import id", slog.Any(logging.KeyError, err))
		return CreateImportdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	msgBytes, err := json.Marshal(msgs)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to marshal import messages", slog.Any(logging.KeyError, err))
		return CreateImportdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	recordedID := &importID
	if _, err = q.CreateImport(ctx, sqlc.CreateImportParams{
		ID:            importID,
		UserID:        userID,
		Kind:          string(kind),
		FormatVersion: profiles.FormatVersion,
		FileSha256:    fileSHA,
		Result:        string(ImportResultRejected),
		Messages:      msgBytes,
	}); err != nil {
		// the messages say what to correct, which the missing log entry does not change
		h.log().ErrorContext(ctx, "failed to record rejected import", slog.Any(logging.KeyError, err))
		recordedID = nil
	}
	return CreateImport422JSONResponse{
		ImportId:         recordedID,
		Kind:             &kind,
		Result:           ImportResultRejected,
		FileSha256:       fileSHA,
		Messages:         toPlausibilityMessages(msgs),
		DiffFromPrevious: []RevisionDiffItem{},
	}, nil
}

func (h Handler) commitImport(
	ctx context.Context,
	userID uuid.UUID,
	kind ImportKind,
	fileSHA string,
	parsed *profiles.ParsedImport,
) (CreateImportResponseObject, error) {
	importID, err := uuid.NewV7()
	if err != nil {
		h.log().ErrorContext(ctx, "failed to generate import id", slog.Any(logging.KeyError, err))
		return CreateImportdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	var summary *ImportRevisionSummary
	var msgs []profiles.Message
	diffs := []RevisionDiffItem{}

	err = db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		parentType, parentMTOW, preMsgs, preErr := h.preValidateImportTx(txCtx, tq, userID, parsed)
		if preErr != nil {
			return preErr
		}
		if profiles.HasErrors(preMsgs) {
			return &importValidationRejectedError{messages: preMsgs}
		}

		allMsgs, dryErr := h.dryRunImport(txCtx, tx, userID, parsed, parentType, parentMTOW)
		if dryErr != nil {
			return dryErr
		}

		// insert app.import before the revision so the revision FK references it cleanly
		msgBytes, mErr := json.Marshal(allMsgs)
		if mErr != nil {
			return fmt.Errorf("failed to marshal import messages: %w", mErr)
		}
		if _, impErr := tq.CreateImport(txCtx, sqlc.CreateImportParams{
			ID:            importID,
			UserID:        userID,
			Kind:          string(kind),
			FormatVersion: profiles.FormatVersion,
			FileSha256:    fileSHA,
			Result:        string(ImportResultOk),
			Messages:      msgBytes,
		}); impErr != nil {
			return fmt.Errorf("failed to insert import record: %w", impErr)
		}

		var applyErr error
		summary, diffs, msgs, applyErr = h.applyImportViaSharedSave(
			txCtx,
			tq,
			userID,
			&importID,
			parsed,
			parentType,
			parentMTOW,
		)
		if applyErr != nil {
			return applyErr
		}
		if profiles.HasErrors(msgs) {
			return &importValidationRejectedError{messages: msgs}
		}
		return nil
	})
	if err != nil {
		var rejErr *importValidationRejectedError
		if errors.As(err, &rejErr) {
			return h.recordRejectedImport(ctx, sqlc.New(h.pool), userID, kind, fileSHA, rejErr.messages)
		}
		if conflict, isConflict := conflictError(err); isConflict {
			return CreateImport409JSONResponse(conflict), nil
		}
		h.log().ErrorContext(ctx, "failed to persist import", slog.Any(logging.KeyError, err))
		return CreateImportdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	return CreateImport200JSONResponse{
		ImportId:         &importID,
		Kind:             &kind,
		Result:           ImportResultOk,
		FileSha256:       fileSHA,
		Messages:         toPlausibilityMessages(msgs),
		Revision:         summary,
		DiffFromPrevious: diffs,
	}, nil
}

// dryRunImport returns the messages of the save of an import, which it rolls back again. app.import takes no update,
// and the revision refers to it, so all messages must be known before its insert.
func (h Handler) dryRunImport(
	ctx context.Context,
	tx pgx.Tx,
	userID uuid.UUID,
	parsed *profiles.ParsedImport,
	parentType aircraftTypeView,
	parentMTOW float64,
) ([]profiles.Message, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to set a savepoint: %w", err)
	}
	_, _, msgs, saveErr := h.applyImportViaSharedSave(ctx, sqlc.New(sp), userID, nil, parsed, parentType, parentMTOW)
	if rollbackErr := sp.Rollback(ctx); saveErr != nil || rollbackErr != nil {
		return nil, errors.Join(saveErr, rollbackErr)
	}
	if profiles.HasErrors(msgs) {
		return nil, &importValidationRejectedError{messages: msgs}
	}
	return msgs, nil
}

func (h Handler) preValidateImportTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	parsed *profiles.ParsedImport,
) (aircraftTypeView, float64, []profiles.Message, error) {
	switch parsed.Kind {
	case profiles.KindPilot:
		msgs, err := validatePilotAgainstSeed(ctx, q, *parsed.Pilot)
		return aircraftTypeView{}, 0, append(msgs, validateImportedDisplaySettings(parsed.Display)...), err

	case profiles.KindMinima:
		limits, err := loadActiveCrosswindLimits(ctx, q, userID)
		if err != nil {
			return aircraftTypeView{}, 0, nil, err
		}
		return aircraftTypeView{}, 0, profiles.ValidatePersonalMinima(*parsed.Minima, limits), nil

	case profiles.KindAircraftType:
		var baselines profiles.FuelAllowanceBaselines
		existing, lookupErr := q.GetAircraftTypeByCode(ctx, sqlc.GetAircraftTypeByCodeParams{
			Code:   parsed.AircraftTypeCode,
			UserID: userID,
		})
		if lookupErr == nil {
			var baseErr error
			baselines, baseErr = loadAircraftTypeFuelBaselines(ctx, q, existing.ID, userID)
			if baseErr != nil {
				return aircraftTypeView{}, 0, nil, baseErr
			}
		} else if !errors.Is(lookupErr, pgx.ErrNoRows) {
			return aircraftTypeView{}, 0, nil, fmt.Errorf("failed to look up aircraft type by code: %w", lookupErr)
		}
		return aircraftTypeView{}, 0, profiles.ValidateAircraftTypeWithBaselines(
			parsed.AircraftTypeCode,
			parsed.AircraftTypeName,
			*parsed.AircraftType,
			baselines,
		), nil

	case profiles.KindRegistration:
		parentView, mtow, found, err := loadParentTypeAndMTOWByCode(ctx, q, parsed.RegistrationTypeCode, userID)
		if err != nil {
			return aircraftTypeView{}, 0, nil, err
		}
		if !found {
			field := "type_code"
			return aircraftTypeView{}, 0, []profiles.Message{{
				Severity: profiles.SeverityError,
				Code:     "unknown_aircraft_type",
				Field:    &field,
				Message:  "parent aircraft type_code was not found",
			}}, nil
		}
		msgs := profiles.ValidateRegistration(parsed.Registration, *parsed.RegistrationData, mtow, h.nowUTC())
		return parentView, mtow, msgs, nil

	default:
		return aircraftTypeView{}, 0, nil, nil
	}
}

func (h Handler) applyImportViaSharedSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	importID *uuid.UUID,
	parsed *profiles.ParsedImport,
	parentType aircraftTypeView,
	parentMTOW float64,
) (*ImportRevisionSummary, []RevisionDiffItem, []profiles.Message, error) {
	switch parsed.Kind {
	case profiles.KindPilot:
		saved, err := h.validateAndSavePilotTx(ctx, q, userID, *parsed.Pilot, nil, importID, parsed.Display)
		if err != nil || profiles.HasErrors(saved.messages) {
			return nil, nil, saved.messages, err
		}
		return &ImportRevisionSummary{
			Id:       saved.row.ID,
			RevNo:    int(saved.row.RevNo),
			DataHash: saved.row.DataHash,
		}, saved.diff, saved.messages, nil

	case profiles.KindMinima:
		saved, err := h.validateAndSaveMinimaTx(ctx, q, userID, *parsed.Minima, nil, importID)
		if err != nil || profiles.HasErrors(saved.messages) {
			return nil, nil, saved.messages, err
		}
		diff := saved.resp.DiffFromPrevious
		if saved.unchanged {
			diff = []RevisionDiffItem{}
		}
		return &ImportRevisionSummary{
			Id:       saved.resp.Current.Id,
			RevNo:    saved.resp.Current.RevNo,
			DataHash: saved.resp.Current.DataHash,
		}, diff, saved.messages, nil

	case profiles.KindAircraftType:
		saved, err := h.validateAndSaveAircraftTypeTx(
			ctx, q, userID, nil, true,
			parsed.AircraftTypeCode, parsed.AircraftTypeName, *parsed.AircraftType, nil, importID,
		)
		if err != nil || profiles.HasErrors(saved.messages) {
			return nil, nil, saved.messages, err
		}
		st := saved.detail.CurrentRevision.Status
		entityID := saved.detail.Id
		diff := saved.detail.DiffFromPrevious
		if saved.unchanged {
			diff = []RevisionDiffItem{}
		}
		return &ImportRevisionSummary{
			Id:          saved.detail.CurrentRevision.Id,
			EntityId:    &entityID,
			RevNo:       saved.detail.CurrentRevision.RevNo,
			DataHash:    saved.detail.CurrentRevision.DataHash,
			Status:      &st,
			ConfirmedAt: saved.detail.CurrentRevision.ConfirmedAt,
		}, diff, saved.messages, nil

	case profiles.KindRegistration:
		saved, err := h.validateAndSaveRegistrationTx(
			ctx, q, userID, nil, true,
			parentType, parentMTOW, parsed.Registration, parsed.RegistrationActive,
			*parsed.RegistrationData, nil, importID,
		)
		if err != nil || profiles.HasErrors(saved.messages) {
			return nil, nil, saved.messages, err
		}
		st := saved.detail.CurrentRevision.Status
		entityID := saved.detail.Id
		diff := saved.detail.DiffFromPrevious
		if saved.unchanged {
			diff = []RevisionDiffItem{}
		}
		return &ImportRevisionSummary{
			Id:          saved.detail.CurrentRevision.Id,
			EntityId:    &entityID,
			RevNo:       saved.detail.CurrentRevision.RevNo,
			DataHash:    saved.detail.CurrentRevision.DataHash,
			Status:      &st,
			ConfirmedAt: saved.detail.CurrentRevision.ConfirmedAt,
		}, diff, saved.messages, nil

	default:
		return nil, []RevisionDiffItem{}, nil, nil
	}
}
