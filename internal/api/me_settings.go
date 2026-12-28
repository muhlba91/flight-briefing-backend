package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

var errSettingsPatchAborted = errors.New("settings patch aborted")

// GetMe returns the authenticated user's session summary, settings, aircraft verification flag and seed status.
// ctx: The request context containing the authenticated session.
// request: The request without parameters.
func (h Handler) GetMe(ctx context.Context, _ GetMeRequestObject) (GetMeResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetMe401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	q := sqlc.New(h.pool)
	settingsRow, err := db.LoadSettingsOrEnsure(ctx, q, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load user settings", slog.Any(logging.KeyError, err))
		return GetMedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	settings, err := mapSettings(settingsRow)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to decode user settings", slog.Any(logging.KeyError, err))
		return GetMedefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	hasUnverified, err := q.HasUnverifiedAircraft(ctx, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to check unverified aircraft", slog.Any(logging.KeyError, err))
		return GetMedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	resp := MeResponse{
		UserId:                  sess.UserID,
		Email:                   sess.Email,
		CsrfToken:               sess.CSRFToken,
		Settings:                settings,
		PreferredRegistrationId: settings.PreferredRegistrationId,
		HasUnverifiedAircraft:   hasUnverified,
		DefaultSeedStatus:       DefaultSeedStatusMissing,
	}

	manifest, err := q.GetSourceManifestWithVersion(ctx, seedSourceName)
	if err == nil {
		resp.DefaultSeedEdition = manifest.Edition
		resp.DefaultSeedValidFrom = toDatePtr(manifest.ValidFrom)
		resp.DefaultSeedValidTo = toDatePtr(manifest.ValidTo)
		resp.DefaultSeedStatus = seedStatusFromRow(manifest, h.nowUTC())
		if manifest.Enabled && manifest.AttributionName != nil && manifest.AttributionUrl != nil {
			resp.DefaultSeedAttribution = &SeedAttribution{
				Name: *manifest.AttributionName,
				Url:  *manifest.AttributionUrl,
			}
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		h.log().ErrorContext(ctx, "failed to load seed manifest", slog.Any(logging.KeyError, err))
		return GetMedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	return GetMe200JSONResponse(resp), nil
}

// GetSettings returns the authenticated user's application settings.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) GetSettings(ctx context.Context, _ GetSettingsRequestObject) (GetSettingsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetSettings401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	row, err := db.LoadSettingsOrEnsure(ctx, sqlc.New(h.pool), sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load settings", slog.Any(logging.KeyError, err))
		return GetSettingsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	settings, err := mapSettings(row)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to decode settings", slog.Any(logging.KeyError, err))
		return GetSettingsdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return GetSettings200JSONResponse(settings), nil
}

// PatchSettings updates the user's application settings and validates preferred_registration_id ownership.
// ctx: The request context.
// request: The settings patch payload.
func (h Handler) PatchSettings(
	ctx context.Context,
	request PatchSettingsRequestObject,
) (PatchSettingsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return PatchSettings401JSONResponse(statusError(http.StatusUnauthorized)), nil
	}
	if request.Body == nil {
		return PatchSettings400JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusBadRequest)}, nil
	}

	patch := *request.Body
	if msgs := validateSettingsPatchFields(patch); len(msgs) > 0 {
		return PatchSettings422JSONResponse{ValidationErrorResponseJSONResponse: validationError(msgs)}, nil
	}

	var out Settings
	var errResp PatchSettingsResponseObject
	err := db.WithTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		var txErr error
		out, errResp, txErr = h.patchSettingsTx(txCtx, sqlc.New(tx), sess.UserID, patch)
		return txErr
	})
	if err != nil {
		if errors.Is(err, errSettingsPatchAborted) && errResp != nil {
			return errResp, nil
		}
		h.log().ErrorContext(ctx, "failed to update settings", slog.Any(logging.KeyError, err))
		return PatchSettingsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return PatchSettings200JSONResponse(out), nil
}

func (h Handler) patchSettingsTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	patch SettingsPatch,
) (Settings, PatchSettingsResponseObject, error) {
	// lock preferred registration before settings to match DeleteRegistration lock order and avoid AB-BA deadlocks
	prefID, prefResp, prefErr := h.lockPreferredRegistrationForPatch(
		ctx,
		q,
		userID,
		patch.PreferredRegistrationId.Value,
	)
	if prefErr != nil {
		return Settings{}, nil, prefErr
	}
	if prefResp != nil {
		return Settings{}, prefResp, errSettingsPatchAborted
	}

	updated, err := updateSettingsInTx(ctx, q, userID, patch, prefID)
	if err != nil {
		return Settings{}, nil, err
	}
	return updated, nil, nil
}

// updateSettingsInTx applies patch to the locked settings of the user, the one path for a patch and an import.
// prefID is the checked preferred registration, which counts when the patch sets one.
func updateSettingsInTx(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	patch SettingsPatch,
	prefID *uuid.UUID,
) (Settings, error) {
	if err := q.EnsureSettingsIfMissing(ctx, userID); err != nil {
		return Settings{}, fmt.Errorf("failed to ensure settings row: %w", err)
	}
	currentRow, err := q.GetSettingsForUpdate(ctx, userID)
	if err != nil {
		return Settings{}, fmt.Errorf("failed to lock current settings: %w", err)
	}
	current, err := mapSettings(currentRow)
	if err != nil {
		return Settings{}, fmt.Errorf("failed to decode current settings: %w", err)
	}

	merged := applyScalarSettingsPatch(current, patch)
	if patch.PreferredRegistrationId.Set {
		merged.PreferredRegistrationId = prefID
	}

	unitsBytes, err := json.Marshal(merged.Units)
	if err != nil {
		return Settings{}, fmt.Errorf("failed to marshal units: %w", err)
	}
	updatedRow, err := q.UpdateSettings(ctx, sqlc.UpdateSettingsParams{
		UserID:                  userID,
		DisplayName:             merged.DisplayName,
		Units:                   unitsBytes,
		TimeDisplay:             string(merged.TimeDisplay),
		Theme:                   string(merged.Theme),
		EtdDefaultRule:          (*string)(merged.EtdDefaultRule),
		PreferredRegistrationID: merged.PreferredRegistrationId,
		EtdBeforeMinDefault:     db.ToInt32Ptr(merged.EtdBeforeMinDefault),
		EtdAfterMinDefault:      db.ToInt32Ptr(merged.EtdAfterMinDefault),
		OfficialBriefingUrl:     merged.OfficialBriefingUrl,
	})
	if err != nil {
		return Settings{}, fmt.Errorf("failed to update settings: %w", err)
	}
	decoded, err := mapSettings(updatedRow)
	if err != nil {
		return Settings{}, fmt.Errorf("failed to decode updated settings: %w", err)
	}
	return decoded, nil
}

func (h Handler) lockPreferredRegistrationForPatch(
	ctx context.Context,
	q *sqlc.Queries,
	userID uuid.UUID,
	requested *uuid.UUID,
) (*uuid.UUID, PatchSettingsResponseObject, error) {
	if requested == nil {
		return nil, nil, nil
	}

	reg, err := q.GetRegistrationByIDForKeyShare(ctx, sqlc.GetRegistrationByIDForKeyShareParams{
		ID:     *requested,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, PatchSettings404JSONResponse(
				codedError(http.StatusNotFound, ErrorCodeRegistrationNotFound),
			), nil
		}
		return nil, nil, fmt.Errorf("failed to lock preferred registration: %w", err)
	}
	if !reg.Active {
		field := "preferred_registration_id"
		return nil, PatchSettings422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError([]profiles.Message{{
				Severity: profiles.SeverityError,
				Code:     "cannot_prefer_inactive_registration",
				Field:    &field,
				Message:  "cannot set an inactive aircraft registration as preferred",
			}}),
		}, nil
	}
	regID := reg.ID
	return &regID, nil, nil
}

func applyScalarSettingsPatch(current Settings, patch SettingsPatch) Settings {
	if patch.DisplayName.Value != nil {
		current.DisplayName = trimOptionalString(*patch.DisplayName.Value)
	}
	if patch.Units != nil {
		current.Units = *patch.Units
	}
	if patch.TimeDisplay != nil {
		current.TimeDisplay = *patch.TimeDisplay
	}
	if patch.Theme != nil {
		current.Theme = *patch.Theme
	}
	switch {
	case patch.EtdDefaultRule.Null:
		current.EtdDefaultRule = nil
	case patch.EtdDefaultRule.Value != nil:
		current.EtdDefaultRule = new(EtdDefaultRule(*patch.EtdDefaultRule.Value))
	}
	if patch.EtdBeforeMinDefault.Set {
		current.EtdBeforeMinDefault = patch.EtdBeforeMinDefault.Value
	}
	if patch.EtdAfterMinDefault.Set {
		current.EtdAfterMinDefault = patch.EtdAfterMinDefault.Value
	}
	if patch.OfficialBriefingUrl.Value != nil {
		current.OfficialBriefingUrl = trimOptionalString(*patch.OfficialBriefingUrl.Value)
	}
	return current
}

func trimOptionalString(v string) *string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func validateSettingsPatchFields(patch SettingsPatch) []profiles.Message {
	msgs := make([]profiles.Message, 0)
	if name := patch.DisplayName.Value; name != nil &&
		utf8.RuneCountInString(strings.TrimSpace(*name)) > maxSettingsTextLength {
		f := "display_name"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "text_too_long",
			Field:    &f,
			Message:  fmt.Sprintf("display_name must be at most %d characters", maxSettingsTextLength),
		})
	}
	if link := patch.OfficialBriefingUrl.Value; link != nil {
		if trimmed := trimOptionalString(*link); trimmed != nil && !profiles.IsHTTPSURL(*trimmed) {
			f := "official_briefing_url"
			msgs = append(msgs, profiles.Message{
				Severity: profiles.SeverityError,
				Code:     "invalid_official_briefing_url",
				Field:    &f,
				Message: "official_briefing_url must be an https address with a host, " +
					"without user info, spaces or control characters, of at most 2048 bytes",
			})
		}
	}
	if rule := patch.EtdDefaultRule; rule.Value != nil && !rule.Null && !EtdDefaultRule(*rule.Value).Valid() {
		f := "etd_default_rule"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_etd_default_rule",
			Field:    &f,
			Message:  "etd_default_rule must be next_hour, plus_30m, plus_1h or plus_2h",
		})
	}
	if patch.TimeDisplay != nil && !patch.TimeDisplay.Valid() {
		f := "time_display"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_time_display",
			Field:    &f,
			Message:  "time_display must be utc or local",
		})
	}
	if patch.Theme != nil && !patch.Theme.Valid() {
		f := "theme"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_theme",
			Field:    &f,
			Message:  "theme must be system, light or dark",
		})
	}
	if patch.Units != nil && !validUnits(*patch.Units) {
		f := "units"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_units",
			Field:    &f,
			Message:  "units contain an unsupported unit value",
		})
	}
	if minutes := patch.EtdBeforeMinDefault.Value; minutes != nil && (*minutes < 0 || *minutes > maxETDWindowMinutes) {
		f := "etd_before_min_default"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_etd_window",
			Field:    &f,
			Message:  fmt.Sprintf("etd_before_min_default must be between 0 and %d", maxETDWindowMinutes),
		})
	}
	if minutes := patch.EtdAfterMinDefault.Value; minutes != nil && (*minutes < 0 || *minutes > maxETDWindowMinutes) {
		f := "etd_after_min_default"
		msgs = append(msgs, profiles.Message{
			Severity: profiles.SeverityError,
			Code:     "invalid_etd_window",
			Field:    &f,
			Message:  fmt.Sprintf("etd_after_min_default must be between 0 and %d", maxETDWindowMinutes),
		})
	}
	return msgs
}

func validUnits(u Units) bool {
	return u.Distance.Valid() &&
		u.Altitude.Valid() &&
		u.Wind.Valid() &&
		u.Mass.Valid() &&
		u.Fuel.Valid() &&
		u.Temperature.Valid()
}

// ListStationPins lists the authenticated user's weather station pins, optionally filtered by aerodrome ICAO.
// ctx: The request context.
// request: The station pin list parameters.
func (h Handler) ListStationPins(
	ctx context.Context,
	request ListStationPinsRequestObject,
) (ListStationPinsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ListStationPins401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	var filterICAO *string
	if request.Params.AerodromeIcao != nil {
		normalized := strings.ToUpper(strings.TrimSpace(*request.Params.AerodromeIcao))
		if normalized != "" {
			filterICAO = &normalized
		}
	}

	rows, err := sqlc.New(h.pool).ListStationPins(ctx, sqlc.ListStationPinsParams{
		UserID:        sess.UserID,
		AerodromeIcao: filterICAO,
	})
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list station pins", slog.Any(logging.KeyError, err))
		return ListStationPinsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	items := make([]StationPin, 0, len(rows))
	for _, r := range rows {
		items = append(items, StationPin{
			Id:            r.ID,
			AerodromeIcao: r.AerodromeIcao,
			StationIcao:   r.StationIcao,
			Role:          StationPinRole(r.Role),
			Note:          r.Note,
		})
	}
	return ListStationPins200JSONResponse{Items: items}, nil
}

// GetSystemStatus returns the active reference seed manifest status and validity window.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) GetSystemStatus(
	ctx context.Context,
	_ GetSystemStatusRequestObject,
) (GetSystemStatusResponseObject, error) {
	if _, ok := h.requireSession(ctx); !ok {
		return GetSystemStatus401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	status, err := SeedStatus(ctx, h.pool, h.nowUTC())
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load seed status", slog.Any(logging.KeyError, err))
		return GetSystemStatusdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return GetSystemStatus200JSONResponse(status), nil
}

func mapSettings(row sqlc.AppSetting) (Settings, error) {
	var units Units
	if len(row.Units) > 0 {
		if err := json.Unmarshal(row.Units, &units); err != nil {
			return Settings{}, fmt.Errorf("failed to unmarshal settings units: %w", err)
		}
	}
	var rule *EtdDefaultRule
	if row.EtdDefaultRule != nil {
		rule = new(EtdDefaultRule(*row.EtdDefaultRule))
	}
	return Settings{
		DisplayName:             row.DisplayName,
		Units:                   units,
		TimeDisplay:             TimeDisplay(row.TimeDisplay),
		Theme:                   Theme(row.Theme),
		EtdDefaultRule:          rule,
		PreferredRegistrationId: uuidPtrToOpenAPI(row.PreferredRegistrationID),
		EtdBeforeMinDefault:     db.ToIntPtr(row.EtdBeforeMinDefault),
		EtdAfterMinDefault:      db.ToIntPtr(row.EtdAfterMinDefault),
		OfficialBriefingUrl:     row.OfficialBriefingUrl,
	}, nil
}
