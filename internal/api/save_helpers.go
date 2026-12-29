package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

type pilotSaveResult struct {
	row      sqlc.AppPilotProfileRevision
	diff     []RevisionDiffItem
	messages []profiles.Message
}

type minimaSaveResult struct {
	resp      PersonalMinimaResponse
	messages  []profiles.Message
	unchanged bool
}

type aircraftTypeSaveResult struct {
	detail    AircraftTypeDetail
	messages  []profiles.Message
	unchanged bool
}

type registrationSaveResult struct {
	detail    RegistrationDetail
	messages  []profiles.Message
	unchanged bool
}

type lockedAircraftType struct {
	targetID  *uuid.UUID
	typeRow   aircraftTypeView
	activeRev *sqlc.AppAircraftTypeRevision
	baselines profiles.FuelAllowanceBaselines
}

type lockedRegistration struct {
	targetID   *uuid.UUID
	nextActive bool
	activeRev  *sqlc.AppRegistrationRevision
}

// confirmRevision runs confirm in a transaction for a revision number which the database can hold.
func confirmRevision[T any](
	ctx context.Context,
	pool *pgxpool.Pool,
	rev int,
	confirm func(ctx context.Context, q *sqlc.Queries, revNo int32) (T, error),
) (T, error) {
	var result T
	if rev < 1 || rev > math.MaxInt32 {
		return result, errRevisionNotConfirmable
	}
	err := db.WithTx(ctx, pool, func(txCtx context.Context, tx pgx.Tx) error {
		var confirmErr error
		//nolint:gosec // checked to fit above
		result, confirmErr = confirm(txCtx, sqlc.New(tx), int32(rev))
		return confirmErr
	})
	return result, err
}

func normalizePilotData(data profiles.PilotData) profiles.PilotData {
	if data.HomeBase == nil {
		return data
	}
	trimmed := strings.ToUpper(strings.TrimSpace(*data.HomeBase))
	if trimmed == "" {
		data.HomeBase = nil
	} else {
		data.HomeBase = &trimmed
	}
	return data
}

// validatePilotAgainstSeed validates a pilot profile. A failed lookup is an error, so that it does not read as
// an unknown aerodrome.
func validatePilotAgainstSeed(
	ctx context.Context,
	q *sqlc.Queries,
	data profiles.PilotData,
) ([]profiles.Message, error) {
	var lookupErr error
	msgs := profiles.ValidatePilot(data, func(icao string) bool {
		_, err := q.GetCurrentSeedAerodromeByICAO(ctx, icao)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			lookupErr = err
		}
		return err == nil
	})
	if lookupErr != nil {
		return nil, fmt.Errorf("failed to look up the home base: %w", lookupErr)
	}
	return msgs, nil
}

func applyOptionalDisplaySettings(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	display *profiles.DisplayPreferences,
) error {
	if display == nil {
		return nil
	}
	return applyImportedDisplaySettings(ctx, q, userID, display)
}

func (h Handler) validateAndSavePilotTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	data profiles.PilotData,
	baseRevNo *int,
	importID *uuid.UUID,
	display *profiles.DisplayPreferences,
) (pilotSaveResult, error) {
	data = normalizePilotData(data)

	msgs, err := validatePilotAgainstSeed(ctx, q, data)
	if err != nil {
		return pilotSaveResult{}, err
	}
	if display != nil {
		msgs = append(msgs, validateImportedDisplaySettings(display)...)
	}
	if profiles.HasErrors(msgs) {
		return pilotSaveResult{messages: msgs}, nil
	}

	if _, lockErr := q.LockUserForUpdate(ctx, userID); lockErr != nil {
		return pilotSaveResult{}, fmt.Errorf("failed to lock user for pilot revision: %w", lockErr)
	}

	prevRow, hasPrev, err := loadLatestPilotRevForSave(ctx, q, userID, baseRevNo)
	if err != nil {
		return pilotSaveResult{}, err
	}

	raw, hash, err := profiles.CanonicalJSON(data)
	if err != nil {
		if errors.Is(err, profiles.ErrDocumentTooLarge) {
			return pilotSaveResult{messages: []profiles.Message{profiles.DocumentTooLargeMessage()}}, nil
		}
		return pilotSaveResult{}, fmt.Errorf("failed to encode pilot profile: %w", err)
	}
	if hasPrev && hash == prevRow.DataHash {
		if dispErr := applyOptionalDisplaySettings(ctx, q, userID, display); dispErr != nil {
			return pilotSaveResult{}, dispErr
		}
		return pilotSaveResult{row: prevRow, diff: []RevisionDiffItem{}, messages: msgs}, nil
	}

	revID, err := uuid.NewV7()
	if err != nil {
		return pilotSaveResult{}, fmt.Errorf("failed to generate pilot revision id: %w", err)
	}
	row, err := q.CreatePilotProfileRevision(ctx, sqlc.CreatePilotProfileRevisionParams{
		ID:       revID,
		UserID:   userID,
		Data:     raw,
		DataHash: hash,
		ImportID: importID,
	})
	if err != nil {
		return pilotSaveResult{}, fmt.Errorf("failed to create pilot profile revision: %w", err)
	}
	if dispErr := applyOptionalDisplaySettings(ctx, q, userID, display); dispErr != nil {
		return pilotSaveResult{}, dispErr
	}
	diffs, err := profiles.DiffJSON(prevRow.Data, raw)
	if err != nil {
		return pilotSaveResult{}, fmt.Errorf("failed to diff pilot profile revision: %w", err)
	}
	return pilotSaveResult{row: row, diff: toDiffItems(diffs), messages: msgs}, nil
}

func loadLatestPilotRevForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	baseRevNo *int,
) (sqlc.AppPilotProfileRevision, bool, error) {
	prev, err := q.GetLatestPilotProfileRevision(ctx, userID)
	hasPrev := false
	currentRevNo := 0
	if err == nil {
		hasPrev = true
		currentRevNo = int(prev.RevNo)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return sqlc.AppPilotProfileRevision{}, false, fmt.Errorf("failed to load latest pilot revision: %w", err)
	}
	if baseRevNo != nil && currentRevNo != *baseRevNo {
		return sqlc.AppPilotProfileRevision{}, false, errStaleRevision
	}
	return prev, hasPrev, nil
}

func (h Handler) validateAndSaveMinimaTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	data profiles.PersonalMinimaData,
	baseRevNo *int,
	importID *uuid.UUID,
) (minimaSaveResult, error) {
	limits, err := loadActiveCrosswindLimits(ctx, q, userID)
	if err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to load active aircraft crosswind limits: %w", err)
	}
	msgs := profiles.ValidatePersonalMinima(data, limits)
	if profiles.HasErrors(msgs) {
		return minimaSaveResult{messages: msgs}, nil
	}

	if _, err = q.LockUserForUpdate(ctx, userID); err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to lock user for minima revision: %w", err)
	}

	existingRows, err := q.GetLatestPersonalMinimaRevisions(ctx, userID)
	if err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to load latest personal minima revisions: %w", err)
	}
	currentRevNo := 0
	if len(existingRows) > 0 {
		currentRevNo = int(existingRows[0].RevNo)
	}
	if baseRevNo != nil && currentRevNo != *baseRevNo {
		return minimaSaveResult{}, errStaleRevision
	}

	raw, hash, err := profiles.CanonicalJSON(data)
	if err != nil {
		if errors.Is(err, profiles.ErrDocumentTooLarge) {
			return minimaSaveResult{messages: []profiles.Message{profiles.DocumentTooLargeMessage()}}, nil
		}
		return minimaSaveResult{}, fmt.Errorf("failed to encode personal minima: %w", err)
	}
	if len(existingRows) > 0 && hash == existingRows[0].DataHash {
		resp, mapErr := mapPersonalMinimaResponse(existingRows, msgs)
		if mapErr != nil {
			return minimaSaveResult{}, fmt.Errorf("failed to map personal minima response: %w", mapErr)
		}
		return minimaSaveResult{resp: resp, messages: msgs, unchanged: true}, nil
	}

	revID, err := uuid.NewV7()
	if err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to generate minima revision id: %w", err)
	}
	if _, err = q.CreatePersonalMinimaRevision(ctx, sqlc.CreatePersonalMinimaRevisionParams{
		ID:       revID,
		UserID:   userID,
		Data:     raw,
		DataHash: hash,
		ImportID: importID,
	}); err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to create personal minima revision: %w", err)
	}

	rows, err := q.GetLatestPersonalMinimaRevisions(ctx, userID)
	if err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to reload personal minima revisions: %w", err)
	}
	resp, err := mapPersonalMinimaResponse(rows, msgs)
	if err != nil {
		return minimaSaveResult{}, fmt.Errorf("failed to map personal minima response: %w", err)
	}
	return minimaSaveResult{resp: resp, messages: msgs}, nil
}

func (h Handler) validateAndSaveAircraftTypeTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	existingID *uuid.UUID,
	upsertByCode bool,
	code string,
	name string,
	data profiles.AircraftTypeData,
	baseRevNo *int,
	importID *uuid.UUID,
) (aircraftTypeSaveResult, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	name = strings.TrimSpace(name)

	locked, err := lockAircraftTypeForSave(ctx, q, userID, existingID, upsertByCode, code, baseRevNo)
	if err != nil {
		return aircraftTypeSaveResult{}, err
	}

	msgs := profiles.ValidateAircraftTypeWithBaselines(code, name, data, locked.baselines)
	if profiles.HasErrors(msgs) {
		return aircraftTypeSaveResult{messages: msgs}, nil
	}

	raw, _, err := profiles.CanonicalJSON(data)
	if err != nil {
		if errors.Is(err, profiles.ErrDocumentTooLarge) {
			return aircraftTypeSaveResult{messages: []profiles.Message{profiles.DocumentTooLargeMessage()}}, nil
		}
		return aircraftTypeSaveResult{}, fmt.Errorf("failed to encode aircraft type data: %w", err)
	}
	_, hash, err := profiles.AircraftTypeSnapshotJSON(code, name, raw)
	if err != nil {
		if errors.Is(err, profiles.ErrDocumentTooLarge) {
			return aircraftTypeSaveResult{messages: []profiles.Message{profiles.DocumentTooLargeMessage()}}, nil
		}
		return aircraftTypeSaveResult{}, fmt.Errorf("failed to encode aircraft type snapshot: %w", err)
	}

	if locked.targetID != nil && locked.activeRev != nil && hash == locked.activeRev.DataHash {
		detail, loadErr := loadAircraftTypeDetail(ctx, q, locked.typeRow, userID, msgs)
		if loadErr != nil {
			return aircraftTypeSaveResult{}, fmt.Errorf("failed to load unchanged aircraft type detail: %w", loadErr)
		}
		return aircraftTypeSaveResult{detail: detail, messages: msgs, unchanged: true}, nil
	}

	typeRow, err := writeAircraftTypeRow(ctx, q, userID, locked.targetID, code, name)
	if err != nil {
		return aircraftTypeSaveResult{}, err
	}

	revID, err := uuid.NewV7()
	if err != nil {
		return aircraftTypeSaveResult{}, fmt.Errorf("failed to generate aircraft type revision id: %w", err)
	}
	if _, err = q.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
		ID:       revID,
		TypeID:   typeRow.ID,
		Code:     typeRow.Code,
		Name:     typeRow.Name,
		Data:     raw,
		DataHash: hash,
		ImportID: importID,
	}); err != nil {
		return aircraftTypeSaveResult{}, fmt.Errorf("failed to create aircraft type revision: %w", err)
	}
	removed, err := prunePreferredPerfOptions(ctx, q, userID, typeRow.ID, nil, data.CruiseProfiles)
	if err != nil {
		return aircraftTypeSaveResult{}, err
	}
	msgs = append(msgs, removed...)

	detail, err := loadAircraftTypeDetail(ctx, q, typeRow, userID, msgs)
	if err != nil {
		return aircraftTypeSaveResult{}, fmt.Errorf("failed to load saved aircraft type detail: %w", err)
	}
	return aircraftTypeSaveResult{detail: detail, messages: msgs}, nil
}

// prunePreferredPerfOptions removes from the registrations of a type, or from one of them, the preferred cruise
// settings which the type does not have, and returns a warning for each.
func prunePreferredPerfOptions(
	ctx context.Context,
	q *sqlc.Queries,
	userID, typeID uuid.UUID,
	only *uuid.UUID,
	cruise *profiles.AircraftTypeCruiseProfiles,
) ([]profiles.Message, error) {
	rows, err := q.ListPreferredPerfOptionsByType(
		ctx, sqlc.ListPreferredPerfOptionsByTypeParams{TypeID: typeID, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("failed to list the preferred cruise settings: %w", err)
	}
	var msgs []profiles.Message
	field := "perf_options"
	for _, row := range rows {
		if only != nil && row.ID != *only {
			continue
		}
		preferred, decodeErr := briefing.DecodePerfOptions(row.PreferredPerfOptions)
		if decodeErr != nil {
			return nil, decodeErr
		}
		if preferred == nil {
			continue
		}
		kept, lost := briefing.PrunePerfOptions(*preferred, cruise)
		if len(lost) == 0 {
			continue
		}
		var raw []byte
		outcome := "it is removed from the preferred ones"
		if kept == nil {
			outcome = "the preferred settings are removed"
		} else if raw, err = json.Marshal(kept); err != nil {
			return nil, fmt.Errorf("failed to encode the cruise settings: %w", err)
		}
		if err = q.SetRegistrationPerfOptions(ctx, sqlc.SetRegistrationPerfOptionsParams{
			PreferredPerfOptions: raw, ID: row.ID, UserID: userID,
		}); err != nil {
			return nil, fmt.Errorf("failed to remove preferred cruise settings: %w", err)
		}
		for _, key := range lost {
			msgs = append(msgs, profiles.Message{
				Severity: profiles.SeverityWarning,
				Code:     "preferred_cruise_setting_removed",
				Field:    &field,
				Message: fmt.Sprintf("%s: the aircraft type does not have the cruise setting %q, so %s",
					row.Registration, key, outcome),
			})
		}
	}
	return msgs, nil
}

func lockAircraftTypeForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	existingID *uuid.UUID,
	upsertByCode bool,
	code string,
	baseRevNo *int,
) (lockedAircraftType, error) {
	if existingID != nil {
		return lockExistingAircraftTypeForSave(ctx, q, userID, *existingID, baseRevNo)
	}
	if upsertByCode {
		return lockAircraftTypeByCodeForSave(ctx, q, userID, code)
	}
	return lockedAircraftType{}, nil
}

func lockExistingAircraftTypeForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	typeID uuid.UUID,
	baseRevNo *int,
) (lockedAircraftType, error) {
	row, err := q.GetAircraftTypeByIDForNoKeyUpdate(ctx, sqlc.GetAircraftTypeByIDForNoKeyUpdateParams{
		ID:     typeID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return lockedAircraftType{}, errNotFound
		}
		return lockedAircraftType{}, fmt.Errorf("failed to lock aircraft type: %w", err)
	}
	activeRev, err := loadActiveAircraftTypeRev(ctx, q, typeID, userID, baseRevNo)
	if err != nil {
		return lockedAircraftType{}, err
	}
	baselines, err := loadAircraftTypeFuelBaselines(ctx, q, typeID, userID)
	if err != nil {
		return lockedAircraftType{}, err
	}
	id := row.ID
	return lockedAircraftType{
		targetID:  &id,
		typeRow:   aircraftTypeView{ID: row.ID, Code: row.Code, Name: row.Name},
		activeRev: activeRev,
		baselines: baselines,
	}, nil
}

func lockAircraftTypeByCodeForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	code string,
) (lockedAircraftType, error) {
	existing, err := q.GetAircraftTypeByCodeForNoKeyUpdate(ctx, sqlc.GetAircraftTypeByCodeForNoKeyUpdateParams{
		Code:   code,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedAircraftType{}, nil
	}
	if err != nil {
		return lockedAircraftType{}, fmt.Errorf("failed to lock aircraft type by code: %w", err)
	}
	activeRev, err := loadActiveAircraftTypeRev(ctx, q, existing.ID, userID, nil)
	if err != nil {
		return lockedAircraftType{}, err
	}
	baselines, err := loadAircraftTypeFuelBaselines(ctx, q, existing.ID, userID)
	if err != nil {
		return lockedAircraftType{}, err
	}
	id := existing.ID
	return lockedAircraftType{
		targetID:  &id,
		typeRow:   aircraftTypeView{ID: existing.ID, Code: existing.Code, Name: existing.Name},
		activeRev: activeRev,
		baselines: baselines,
	}, nil
}

func loadActiveAircraftTypeRev(
	ctx context.Context,
	q *sqlc.Queries,
	typeID uuid.UUID,
	userID uuid.UUID,
	baseRevNo *int,
) (*sqlc.AppAircraftTypeRevision, error) {
	revs, err := q.GetLatestAircraftTypeRevisions(ctx, sqlc.GetLatestAircraftTypeRevisionsParams{
		TypeID: typeID,
		UserID: userID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to check aircraft type revision: %w", err)
	}
	if len(revs) == 0 {
		return nil, fmt.Errorf("aircraft type has no revision: %w", errNotFound)
	}
	if baseRevNo != nil && int(revs[0].RevNo) != *baseRevNo {
		return nil, errStaleRevision
	}
	return &revs[0], nil
}

func loadAircraftTypeFuelBaselines(
	ctx context.Context,
	q *sqlc.Queries,
	typeID uuid.UUID,
	userID uuid.UUID,
) (profiles.FuelAllowanceBaselines, error) {
	rows, err := q.ListAircraftTypeRevisionsAsc(ctx, sqlc.ListAircraftTypeRevisionsAscParams{
		TypeID: typeID,
		UserID: userID,
	})
	if err != nil {
		return profiles.FuelAllowanceBaselines{}, fmt.Errorf("failed to load aircraft type revision history: %w", err)
	}
	records := make([]profiles.RevisionFuelRecord, 0, len(rows))
	for _, r := range rows {
		records = append(records, profiles.RevisionFuelRecord{
			Status: r.Status,
			Data:   r.Data,
		})
	}
	return profiles.ExtractFuelAllowanceBaselines(records), nil
}

func writeAircraftTypeRow(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	targetID *uuid.UUID,
	code string,
	name string,
) (aircraftTypeView, error) {
	if targetID != nil {
		updated, err := q.UpdateAircraftType(ctx, sqlc.UpdateAircraftTypeParams{
			ID:     *targetID,
			UserID: userID,
			Code:   code,
			Name:   name,
		})
		if err != nil {
			return aircraftTypeView{}, fmt.Errorf("failed to update aircraft type: %w", err)
		}
		return aircraftTypeView{ID: updated.ID, Code: updated.Code, Name: updated.Name}, nil
	}
	return createAircraftTypeRow(ctx, q, userID, code, name)
}

func createAircraftTypeRow(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	code string,
	name string,
) (aircraftTypeView, error) {
	typeID, err := uuid.NewV7()
	if err != nil {
		return aircraftTypeView{}, fmt.Errorf("failed to generate aircraft type id: %w", err)
	}
	created, err := q.CreateAircraftType(ctx, sqlc.CreateAircraftTypeParams{
		ID:     typeID,
		UserID: userID,
		Code:   code,
		Name:   name,
	})
	if err != nil {
		return aircraftTypeView{}, fmt.Errorf("failed to create aircraft type: %w", err)
	}
	return aircraftTypeView{ID: created.ID, Code: created.Code, Name: created.Name}, nil
}

type regRowView struct {
	ID           uuid.UUID
	Registration string
	TypeID       uuid.UUID
	Active       bool
}

func (h Handler) validateAndSaveRegistrationTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	existingID *uuid.UUID,
	upsertByReg bool,
	typeRow aircraftTypeView,
	typeMTOW float64,
	regStr string,
	active *bool,
	data profiles.RegistrationData,
	baseRevNo *int,
	importID *uuid.UUID,
) (registrationSaveResult, error) {
	regStr = strings.ToUpper(strings.TrimSpace(regStr))

	msgs := profiles.ValidateRegistration(regStr, data, typeMTOW, h.nowUTC())
	if profiles.HasErrors(msgs) {
		return registrationSaveResult{messages: msgs}, nil
	}

	raw, _, err := profiles.CanonicalJSON(data)
	if err != nil {
		if errors.Is(err, profiles.ErrDocumentTooLarge) {
			return registrationSaveResult{messages: []profiles.Message{profiles.DocumentTooLargeMessage()}}, nil
		}
		return registrationSaveResult{}, fmt.Errorf("failed to encode registration data: %w", err)
	}

	locked, err := lockRegistrationForSave(
		ctx,
		q,
		userID,
		existingID,
		upsertByReg,
		regStr,
		active,
		baseRevNo,
	)
	if err != nil {
		return registrationSaveResult{}, err
	}

	_, hash, err := profiles.RegistrationSnapshotJSON(regStr, typeRow.Code, locked.nextActive, raw)
	if err != nil {
		if errors.Is(err, profiles.ErrDocumentTooLarge) {
			return registrationSaveResult{messages: []profiles.Message{profiles.DocumentTooLargeMessage()}}, nil
		}
		return registrationSaveResult{}, fmt.Errorf("failed to encode registration snapshot: %w", err)
	}

	if isUnchangedRegistration(locked, typeRow.ID, hash) {
		detail, loadErr := loadSavedRegistrationDetail(ctx, q, userID, regView{
			ID:           *locked.targetID,
			Registration: regStr,
			TypeID:       typeRow.ID,
			TypeCode:     typeRow.Code,
			TypeName:     typeRow.Name,
			Active:       locked.nextActive,
		}, msgs)
		if loadErr != nil {
			return registrationSaveResult{}, loadErr
		}
		return registrationSaveResult{detail: detail, messages: msgs, unchanged: true}, nil
	}

	regRow, err := persistRegistrationAndRevision(
		ctx,
		q,
		userID,
		locked.targetID,
		typeRow,
		regStr,
		locked.nextActive,
		raw,
		hash,
		importID,
	)
	if err != nil {
		return registrationSaveResult{}, err
	}
	// preferred cruise settings belong to the type which the registration had
	if locked.activeRev != nil && locked.activeRev.TypeID != typeRow.ID {
		removed, pruneErr := prunePerfOptionsOfRegistration(ctx, q, userID, typeRow.ID, regRow.ID)
		if pruneErr != nil {
			return registrationSaveResult{}, pruneErr
		}
		msgs = append(msgs, removed...)
	}

	detail, err := loadSavedRegistrationDetail(ctx, q, userID, regView{
		ID:           regRow.ID,
		Registration: regRow.Registration,
		TypeID:       regRow.TypeID,
		TypeCode:     typeRow.Code,
		TypeName:     typeRow.Name,
		Active:       regRow.Active,
	}, msgs)
	if err != nil {
		return registrationSaveResult{}, err
	}
	return registrationSaveResult{detail: detail, messages: msgs}, nil
}

func prunePerfOptionsOfRegistration(
	ctx context.Context,
	q *sqlc.Queries,
	userID, typeID, regID uuid.UUID,
) ([]profiles.Message, error) {
	rev, err := q.GetLatestAircraftTypeRevisionIncludingDeleted(
		ctx, sqlc.GetLatestAircraftTypeRevisionIncludingDeletedParams{TypeID: typeID, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("failed to load the aircraft type revision: %w", err)
	}
	var data profiles.AircraftTypeData
	if err = json.Unmarshal(rev.Data, &data); err != nil {
		return nil, fmt.Errorf("failed to decode aircraft type revision data: %w", err)
	}
	return prunePreferredPerfOptions(ctx, q, userID, typeID, &regID, data.CruiseProfiles)
}

func isUnchangedRegistration(locked lockedRegistration, typeID uuid.UUID, hash string) bool {
	return locked.targetID != nil &&
		locked.activeRev != nil &&
		hash == locked.activeRev.DataHash &&
		locked.activeRev.TypeID == typeID
}

func persistRegistrationAndRevision(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	targetID *uuid.UUID,
	typeRow aircraftTypeView,
	regStr string,
	active bool,
	raw []byte,
	hash string,
	importID *uuid.UUID,
) (regRowView, error) {
	regRow, err := writeRegistrationRow(ctx, q, userID, targetID, typeRow.ID, regStr, active)
	if err != nil {
		return regRowView{}, err
	}

	revID, err := uuid.NewV7()
	if err != nil {
		return regRowView{}, fmt.Errorf("failed to generate registration revision id: %w", err)
	}
	if _, err = q.CreateRegistrationRevision(ctx, sqlc.CreateRegistrationRevisionParams{
		ID:             revID,
		RegistrationID: regRow.ID,
		Registration:   regRow.Registration,
		TypeID:         regRow.TypeID,
		TypeCode:       typeRow.Code,
		Active:         regRow.Active,
		Data:           raw,
		DataHash:       hash,
		ImportID:       importID,
	}); err != nil {
		return regRowView{}, fmt.Errorf("failed to create registration revision: %w", err)
	}
	return regRow, nil
}

func loadSavedRegistrationDetail(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	rv regView,
	msgs []profiles.Message,
) (RegistrationDetail, error) {
	preferredID, err := loadPreferredRegistrationID(ctx, q, userID)
	if err != nil {
		return RegistrationDetail{}, err
	}
	isPref := preferredID != nil && *preferredID == rv.ID
	detail, err := loadRegistrationDetail(ctx, q, rv, userID, isPref, msgs)
	if err != nil {
		return RegistrationDetail{}, fmt.Errorf("failed to load saved registration detail: %w", err)
	}
	return detail, nil
}

func lockRegistrationForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	existingID *uuid.UUID,
	upsertByReg bool,
	regStr string,
	active *bool,
	baseRevNo *int,
) (lockedRegistration, error) {
	if existingID != nil {
		return lockExistingRegistrationForSave(ctx, q, userID, *existingID, active, baseRevNo)
	}
	if upsertByReg {
		return lockRegistrationByRegForSave(ctx, q, userID, regStr, active)
	}
	return lockedRegistration{nextActive: resolveNextActive(true, active)}, nil
}

func lockExistingRegistrationForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	regID uuid.UUID,
	active *bool,
	baseRevNo *int,
) (lockedRegistration, error) {
	locked, err := q.GetRegistrationByIDForNoKeyUpdate(ctx, sqlc.GetRegistrationByIDForNoKeyUpdateParams{
		ID:     regID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return lockedRegistration{}, errNotFound
		}
		return lockedRegistration{}, fmt.Errorf("failed to lock registration: %w", err)
	}
	activeRev, err := loadActiveRegistrationRev(ctx, q, regID, userID, baseRevNo)
	if err != nil {
		return lockedRegistration{}, err
	}
	id := locked.ID
	return lockedRegistration{
		targetID:   &id,
		nextActive: resolveNextActive(locked.Active, active),
		activeRev:  activeRev,
	}, nil
}

func lockRegistrationByRegForSave(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	regStr string,
	active *bool,
) (lockedRegistration, error) {
	existing, err := q.GetRegistrationByRegForNoKeyUpdate(ctx, sqlc.GetRegistrationByRegForNoKeyUpdateParams{
		Registration: regStr,
		UserID:       userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedRegistration{nextActive: resolveNextActive(true, active)}, nil
	}
	if err != nil {
		return lockedRegistration{}, fmt.Errorf("failed to lock registration: %w", err)
	}
	activeRev, err := loadActiveRegistrationRev(ctx, q, existing.ID, userID, nil)
	if err != nil {
		return lockedRegistration{}, err
	}
	// preserve existing active flag when an import omits active
	id := existing.ID
	return lockedRegistration{
		targetID:   &id,
		nextActive: resolveNextActive(existing.Active, active),
		activeRev:  activeRev,
	}, nil
}

func loadActiveRegistrationRev(
	ctx context.Context,
	q *sqlc.Queries,
	regID uuid.UUID,
	userID uuid.UUID,
	baseRevNo *int,
) (*sqlc.AppRegistrationRevision, error) {
	revs, err := q.GetLatestRegistrationRevisions(ctx, sqlc.GetLatestRegistrationRevisionsParams{
		RegistrationID: regID,
		UserID:         userID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to check registration revision: %w", err)
	}
	if len(revs) == 0 {
		return nil, fmt.Errorf("registration has no revision: %w", errNotFound)
	}
	if baseRevNo != nil && int(revs[0].RevNo) != *baseRevNo {
		return nil, errStaleRevision
	}
	return &revs[0], nil
}

func resolveNextActive(fallback bool, override *bool) bool {
	if override != nil {
		return *override
	}
	return fallback
}

func writeRegistrationRow(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	targetID *uuid.UUID,
	typeID uuid.UUID,
	regStr string,
	active bool,
) (regRowView, error) {
	if targetID != nil {
		updated, err := q.UpdateRegistration(ctx, sqlc.UpdateRegistrationParams{
			ID:           *targetID,
			UserID:       userID,
			Registration: regStr,
			TypeID:       typeID,
			Active:       active,
		})
		if err != nil {
			return regRowView{}, fmt.Errorf("failed to update registration: %w", err)
		}
		return regRowView{
			ID:           updated.ID,
			Registration: updated.Registration,
			TypeID:       updated.TypeID,
			Active:       updated.Active,
		}, nil
	}
	return createRegistrationRow(ctx, q, userID, typeID, regStr, active)
}

func createRegistrationRow(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	typeID uuid.UUID,
	regStr string,
	active bool,
) (regRowView, error) {
	regID, err := uuid.NewV7()
	if err != nil {
		return regRowView{}, fmt.Errorf("failed to generate registration id: %w", err)
	}
	created, err := q.CreateRegistration(ctx, sqlc.CreateRegistrationParams{
		ID:           regID,
		UserID:       userID,
		Registration: regStr,
		TypeID:       typeID,
		Active:       active,
	})
	if err != nil {
		return regRowView{}, fmt.Errorf("failed to create registration: %w", err)
	}
	return regRowView{
		ID:           created.ID,
		Registration: created.Registration,
		TypeID:       created.TypeID,
		Active:       created.Active,
	}, nil
}

func loadActiveCrosswindLimits(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) ([]float64, error) {
	rows, err := q.GetActiveTypeLatestData(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query active aircraft type crosswind data: %w", err)
	}
	limits := make([]float64, 0, len(rows))
	for _, raw := range rows {
		if limit, ok := profiles.ExtractCrosswindLimitFromJSON(raw); ok && limit > 0 {
			limits = append(limits, limit)
		}
	}
	return limits, nil
}

func toProfileAircraftTypeData(in AircraftTypeData) profiles.AircraftTypeData {
	out := profiles.AircraftTypeData{
		VerificationCaveat: in.VerificationCaveat,
		Limitations: profiles.AircraftTypeLimitations{
			MaxDemonstratedCrosswindKt: in.Limitations.MaxDemonstratedCrosswindKt,
			MTOWKg:                     in.Limitations.MtowKg,
			MTOWNativeLb:               in.Limitations.MtowNativeLb,
			MTOWNativeKg:               in.Limitations.MtowNativeKg,
			MaxRampKg:                  in.Limitations.MaxRampKg,
			MaxRampNativeLb:            in.Limitations.MaxRampNativeLb,
			MaxLandingKg:               in.Limitations.MaxLandingKg,
			MaxBaggageKg:               in.Limitations.MaxBaggageKg,
			MaxBaggageNativeLb:         in.Limitations.MaxBaggageNativeLb,
			ServiceCeilingFt:           in.Limitations.ServiceCeilingFt,
			AbsoluteCeilingFt:          in.Limitations.AbsoluteCeilingFt,
			MaxOperatingAltitudeFt:     in.Limitations.MaxOperatingAltitudeFt,
			MaxOperatingAltitudeNote:   in.Limitations.MaxOperatingAltitudeNote,
		},
		Fuel: profiles.AircraftTypeFuel{
			TotalL:               in.Fuel.TotalL,
			UnusableL:            in.Fuel.UnusableL,
			UsableL:              in.Fuel.UsableL,
			TotalNativeGal:       in.Fuel.TotalNativeGal,
			TotalPerTankL:        in.Fuel.TotalPerTankL,
			UnusableNativeGal:    in.Fuel.UnusableNativeGal,
			UnusablePerTankL:     in.Fuel.UnusablePerTankL,
			UsableNativeGal:      in.Fuel.UsableNativeGal,
			UsablePerTankL:       in.Fuel.UsablePerTankL,
			PrimaryFuel:          in.Fuel.PrimaryFuel,
			PrimaryFuelNote:      in.Fuel.PrimaryFuelNote,
			AlternateFuel:        in.Fuel.AlternateFuel,
			AlternateFuelNote:    in.Fuel.AlternateFuelNote,
			FuelDensityKgPerL:    in.Fuel.FuelDensityKgPerL,
			FuelDensityNote:      in.Fuel.FuelDensityNote,
			TaxiFuelL:            in.Fuel.TaxiFuelL,
			POHTaxiFuelL:         in.Fuel.PohTaxiFuelL,
			TaxiFuelNativeLb:     in.Fuel.TaxiFuelNativeLb,
			TaxiFuelNote:         in.Fuel.TaxiFuelNote,
			LandingAllowanceL:    in.Fuel.LandingAllowanceL,
			POHLandingAllowanceL: in.Fuel.PohLandingAllowanceL,
			LandingAllowanceNote: in.Fuel.LandingAllowanceNote,
		},
		CruiseDefault: profiles.AircraftTypeCruiseDefault{
			TASKt:                  in.CruiseDefault.TasKt,
			FuelFlowLH:             in.CruiseDefault.FuelFlowLH,
			Profile:                in.CruiseDefault.Profile,
			ReferencePressureAltFt: in.CruiseDefault.ReferencePressureAltFt,
			WheelFairingsInstalled: in.CruiseDefault.WheelFairingsInstalled,
			TASNote:                in.CruiseDefault.TasNote,
			FuelFlowGPH:            in.CruiseDefault.FuelFlowGph,
			RPM:                    in.CruiseDefault.Rpm,
			MPInHg:                 in.CruiseDefault.MpInHg,
		},
	}
	if in.Limitations.VSpeeds != nil {
		out.Limitations.VSpeeds = *in.Limitations.VSpeeds
	}
	if in.Sources != nil {
		out.Sources = *in.Sources
	}
	if in.Identity != nil {
		out.Identity = &profiles.AircraftTypeIdentity{
			Code:                  in.Identity.Code,
			Name:                  in.Identity.Name,
			ICAOTypeDesignator:    in.Identity.IcaoTypeDesignator,
			WTC:                   in.Identity.Wtc,
			EngineModel:           in.Identity.EngineModel,
			PropellerModel:        in.Identity.PropellerModel,
			Carburetted:           in.Identity.Carburetted,
			FIKI:                  in.Identity.Fiki,
			ICAOTypeNote:          in.Identity.IcaoTypeNote,
			CarburettedNote:       in.Identity.CarburettedNote,
			VariantsNote:          in.Identity.VariantsNote,
			VariantCruiseVerified: in.Identity.VariantCruiseVerified,
			POHRef:                in.Identity.PohRef,
		}
	}
	out.CruiseProfiles = toProfileCruiseProfiles(in.CruiseProfiles)
	return out
}

func toProfileCruiseProfiles(in *AircraftTypeCruiseProfiles) *profiles.AircraftTypeCruiseProfiles {
	if in == nil {
		return nil
	}
	cp := &profiles.AircraftTypeCruiseProfiles{
		Notes:                     in.Notes,
		WheelFairingsAdjustmentKt: in.WheelFairingsAdjustmentKt,
		NonISACorrection:          in.NonIsaCorrection,
	}
	if in.Profiles != nil {
		cp.Profiles = make(map[string]profiles.AircraftCruiseProfile, len(*in.Profiles))
		for k, p := range *in.Profiles {
			prof := profiles.AircraftCruiseProfile{
				Label:              p.Label,
				PowerPct:           p.PowerPct,
				Mixture:            p.Mixture,
				FuelFlowGPH:        p.FuelFlowGph,
				FuelFlowLH:         p.FuelFlowLH,
				FuelFlowSkyDemonLH: p.FuelFlowSkydemonLH,
				Note:               p.Note,
			}
			if p.Points != nil {
				prof.Points = *p.Points
			}
			cp.Profiles[k] = prof
		}
	}
	return cp
}

func toProfileRegistrationData(in RegistrationData) profiles.RegistrationData {
	out := profiles.RegistrationData{
		VerificationCaveat:       in.VerificationCaveat,
		Variant:                  in.Variant,
		SerialNumber:             in.SerialNumber,
		Operator:                 in.Operator,
		FuelFlowFactorPct:        in.FuelFlowFactorPct,
		TypePOHApplicabilityNote: in.TypePohApplicabilityNote,
		WeightAndBalance: profiles.RegistrationWeightAndBalance{
			EmptyMassKg:           in.WeightAndBalance.EmptyMassKg,
			EmptyArmM:             in.WeightAndBalance.EmptyArmM,
			EmptyMassLb:           in.WeightAndBalance.EmptyMassLb,
			EmptyArmIn:            in.WeightAndBalance.EmptyArmIn,
			EmptyArmComputedM:     in.WeightAndBalance.EmptyArmComputedM,
			EmptyArmComputedIn:    in.WeightAndBalance.EmptyArmComputedIn,
			EmptyMomentKgM:        in.WeightAndBalance.EmptyMomentKgM,
			EmptyMomentInLb:       in.WeightAndBalance.EmptyMomentInLb,
			WeighingDate:          in.WeightAndBalance.WeighingDate,
			WeighingReportInInput: in.WeightAndBalance.WeighingReportInInputs,
			WeighingDoc:           in.WeightAndBalance.WeighingDoc,
			WBExcelCrosscheck:     in.WeightAndBalance.WbExcelCrosscheck,
			SkyDemonCrosscheck:    in.WeightAndBalance.SkydemonCrosscheck,
		},
	}
	if in.FplFields != nil {
		out.FPLFields = *in.FplFields
	}
	if in.InstalledAvionicsNotes != nil {
		out.InstalledAvionicsNotes = *in.InstalledAvionicsNotes
	}
	if in.Sources != nil {
		out.Sources = *in.Sources
	}
	return out
}

// importedSettingsPatch returns the settings which the display preferences of an import change.
func importedSettingsPatch(disp *profiles.DisplayPreferences) SettingsPatch {
	patch := SettingsPatch{
		DisplayName:    TextPatch{Value: disp.DisplayName},
		EtdDefaultRule: TextPatch{Value: disp.ETDDefaultRule},
	}
	if disp.TimeDisplay != nil {
		td := TimeDisplay(*disp.TimeDisplay)
		patch.TimeDisplay = &td
	}
	if disp.Theme != nil {
		th := Theme(*disp.Theme)
		patch.Theme = &th
	}
	if disp.Units != nil {
		u := Units{
			Distance:    DistanceUnit(disp.Units.Distance),
			Altitude:    AltitudeUnit(disp.Units.Altitude),
			Wind:        WindUnit(disp.Units.Wind),
			Mass:        MassUnit(disp.Units.Mass),
			Fuel:        FuelUnit(disp.Units.Fuel),
			Temperature: TemperatureUnit(disp.Units.Temperature),
		}
		patch.Units = &u
	}
	return patch
}

func validateImportedDisplaySettings(disp *profiles.DisplayPreferences) []profiles.Message {
	if disp == nil {
		return nil
	}
	msgs := validateSettingsPatchFields(importedSettingsPatch(disp))
	for i := range msgs {
		if msgs[i].Field != nil {
			prefixed := "display." + *msgs[i].Field
			msgs[i].Field = &prefixed
		}
	}
	return msgs
}

func applyImportedDisplaySettings(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	disp *profiles.DisplayPreferences,
) error {
	if _, err := updateSettingsInTx(ctx, q, userID, importedSettingsPatch(disp), nil); err != nil {
		return fmt.Errorf("failed to apply imported display settings: %w", err)
	}
	return nil
}
