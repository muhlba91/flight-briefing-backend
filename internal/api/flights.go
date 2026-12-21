package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

// GetQuickCheckDefaults returns pre-filled ETD, window, recent aerodromes, and preferred aircraft defaults.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) GetQuickCheckDefaults(
	ctx context.Context,
	_ GetQuickCheckDefaultsRequestObject,
) (GetQuickCheckDefaultsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetQuickCheckDefaults401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return GetQuickCheckDefaultsdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	defs, err := h.briefing.GetQuickCheckDefaults(ctx, sess.UserID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load quick-check defaults", slog.Any(logging.KeyError, err))
		return GetQuickCheckDefaultsdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	recent := defs.RecentAerodromes
	if recent == nil {
		recent = []string{}
	}
	return GetQuickCheckDefaults200JSONResponse{
		EtdUtc:                  defs.ETDUTC,
		EtdBeforeMin:            defs.ETDBeforeMin,
		EtdAfterMin:             defs.ETDAfterMin,
		RecentAerodromes:        recent,
		HomeBase:                defs.HomeBase,
		ResolvedRegistrationId:  uuidPtrToOpenAPI(defs.ResolvedRegistrationID),
		ResolutionSource:        AircraftResolutionSource(defs.ResolutionSource),
		PreferredRegistrationId: uuidPtrToOpenAPI(defs.PreferredRegistrationID),
		PreferredInactive:       defs.PreferredInactive,
	}, nil
}

// ListFlights lists the authenticated user's flights with their latest snapshot summary.
// ctx: The request context.
// request: Optional limit query parameter.
func (h Handler) ListFlights(
	ctx context.Context,
	request ListFlightsRequestObject,
) (ListFlightsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ListFlights401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return ListFlightsdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	rows, err := h.briefing.ListFlights(ctx, sess.UserID, request.Params.Limit)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list flights", slog.Any(logging.KeyError, err))
		return ListFlightsdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	items := make([]FlightSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapAPIFlightSummary(r))
	}
	return ListFlights200JSONResponse{Items: items}, nil
}

// CreateFlight creates a single-aerodrome quick-check flight and evaluates its initial briefing snapshot.
// ctx: The request context.
// request: The flight creation payload.
func (h Handler) CreateFlight(
	ctx context.Context,
	request CreateFlightRequestObject,
) (CreateFlightResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return CreateFlight401JSONResponse(statusError(http.StatusUnauthorized)), nil
	}
	if request.Body == nil {
		return CreateFlight400JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusBadRequest),
		}, nil
	}
	if h.briefing == nil {
		return CreateFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, err := h.briefing.CreateQuickCheck(ctx, sess.UserID, briefing.CreateQuickCheckParams{
		TargetAerodrome: request.Body.TargetAerodrome,
		ETDUTC:          request.Body.EtdUtc,
		ETDBeforeMin:    request.Body.EtdBeforeMin,
		ETDAfterMin:     request.Body.EtdAfterMin,
		RegistrationID:  openAPIUUIDPtrToStd(request.Body.RegistrationId),
		Title:           request.Body.Title,
	})
	if err != nil {
		return h.mapCreateFlightError(ctx, err), nil
	}
	return CreateFlight201JSONResponse(mapAPIFlightDetail(detail)), nil
}

// GetFlight returns a single flight with its latest briefing snapshot and change-since-mark diff.
// ctx: The request context.
// request: The target flight UUID.
func (h Handler) GetFlight(
	ctx context.Context,
	request GetFlightRequestObject,
) (GetFlightResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetFlight401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return GetFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, err := h.briefing.GetFlight(ctx, sess.UserID, request.Id)
	if err != nil {
		if errors.Is(err, briefing.ErrFlightNotFound) {
			return GetFlight404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to get flight", slog.Any(logging.KeyError, err))
		return GetFlightdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return GetFlight200JSONResponse(mapAPIFlightDetail(detail)), nil
}

// DeleteFlight deletes a flight and all of its immutable briefing snapshots.
// ctx: The request context.
// request: The target flight UUID.
func (h Handler) DeleteFlight(
	ctx context.Context,
	request DeleteFlightRequestObject,
) (DeleteFlightResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return DeleteFlight401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return DeleteFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	err := h.briefing.DeleteFlight(ctx, sess.UserID, request.Id)
	if err != nil {
		if errors.Is(err, briefing.ErrFlightNotFound) {
			return DeleteFlight404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to delete flight", slog.Any(logging.KeyError, err))
		return DeleteFlightdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return DeleteFlight204Response{}, nil
}

// RefreshFlight re-fetches weather for a flight and appends a new briefing snapshot.
// ctx: The request context.
// request: The target flight UUID.
func (h Handler) RefreshFlight(
	ctx context.Context,
	request RefreshFlightRequestObject,
) (RefreshFlightResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return RefreshFlight401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return RefreshFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, err := h.briefing.RefreshFlight(ctx, sess.UserID, request.Id)
	if err != nil {
		if errors.Is(err, briefing.ErrFlightNotFound) || errors.Is(err, briefing.ErrAerodromeNotFound) {
			return RefreshFlight404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		if errors.Is(err, briefing.ErrConflict) {
			return RefreshFlight409JSONResponse(statusError(http.StatusConflict)), nil
		}
		h.log().ErrorContext(ctx, "failed to refresh flight", slog.Any(logging.KeyError, err))
		return RefreshFlightdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return RefreshFlight200JSONResponse(mapAPIFlightDetail(detail)), nil
}

// MarkFlightBriefed marks a flight as briefed against the latest or specified snapshot.
// ctx: The request context.
// request: The target flight UUID and optional snapshot_id body.
func (h Handler) MarkFlightBriefed(
	ctx context.Context,
	request MarkFlightBriefedRequestObject,
) (MarkFlightBriefedResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return MarkFlightBriefed401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return MarkFlightBriefeddefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	var snapID *uuid.UUID
	if request.Body != nil {
		snapID = openAPIUUIDPtrToStd(request.Body.SnapshotId)
	}
	detail, err := h.briefing.MarkFlightBriefed(ctx, sess.UserID, request.Id, snapID)
	if err != nil {
		if errors.Is(err, briefing.ErrFlightNotFound) || errors.Is(err, briefing.ErrSnapshotNotFound) {
			return MarkFlightBriefed404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to mark flight briefed", slog.Any(logging.KeyError, err))
		return MarkFlightBriefeddefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return MarkFlightBriefed200JSONResponse(mapAPIFlightDetail(detail)), nil
}

// UnmarkFlightBriefed clears the briefed mark on a flight.
// ctx: The request context.
// request: The target flight UUID.
func (h Handler) UnmarkFlightBriefed(
	ctx context.Context,
	request UnmarkFlightBriefedRequestObject,
) (UnmarkFlightBriefedResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return UnmarkFlightBriefed401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return UnmarkFlightBriefeddefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, err := h.briefing.UnmarkFlightBriefed(ctx, sess.UserID, request.Id)
	if err != nil {
		if errors.Is(err, briefing.ErrFlightNotFound) {
			return UnmarkFlightBriefed404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to unmark flight", slog.Any(logging.KeyError, err))
		return UnmarkFlightBriefeddefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return UnmarkFlightBriefed200JSONResponse(mapAPIFlightDetail(detail)), nil
}

func (h Handler) mapCreateFlightError(ctx context.Context, err error) CreateFlightResponseObject {
	var valErr *briefing.ValidationError
	if errors.As(err, &valErr) {
		return CreateFlight422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(valErr.Messages),
		}
	}
	if errors.Is(err, briefing.ErrInactiveRegistration) {
		return CreateFlight422JSONResponse{
			ValidationErrorResponseJSONResponse: inactiveRegistrationValidationError(),
		}
	}
	if errors.Is(err, briefing.ErrAerodromeNotFound) || errors.Is(err, briefing.ErrRegistrationNotFound) {
		return CreateFlight404JSONResponse(statusError(http.StatusNotFound))
	}
	if errors.Is(err, briefing.ErrConflict) {
		return CreateFlight409JSONResponse(statusError(http.StatusConflict))
	}
	h.log().ErrorContext(ctx, "failed to create flight", slog.Any(logging.KeyError, err))
	return CreateFlightdefaultJSONResponse{
		Body:       statusError(http.StatusInternalServerError),
		StatusCode: http.StatusInternalServerError,
	}
}

func inactiveRegistrationValidationError() ValidationErrorResponseJSONResponse {
	field := "registration_id"
	return validationError([]profiles.Message{{
		Severity: profiles.SeverityError,
		Code:     "inactive_registration",
		Field:    &field,
		Message:  "aircraft registration is inactive",
	}})
}

func openAPIUUIDPtrToStd(id *openapi_types.UUID) *uuid.UUID {
	if id == nil {
		return nil
	}
	val := *id
	return &val
}

func mapAPIDirection(d briefing.Direction) Direction {
	var sub *RatingSubType
	if d.SubType != nil {
		s := RatingSubType(*d.SubType)
		sub = &s
	}
	return Direction{
		Rating:  Rating(d.Rating),
		SubType: sub,
	}
}

func mapAPIDirectionPtr(d *briefing.Direction) *Direction {
	if d == nil {
		return nil
	}
	mapped := mapAPIDirection(*d)
	return &mapped
}

func mapAPIFlightSummary(s briefing.FlightSummary) FlightSummary {
	return FlightSummary{
		Id:                      s.ID,
		Title:                   s.Title,
		RouteId:                 uuidPtrToOpenAPI(s.RouteID),
		TargetAerodrome:         s.TargetAerodrome,
		EtdUtc:                  s.ETDUTC,
		EtdBeforeMin:            s.ETDBeforeMin,
		EtdAfterMin:             s.ETDAfterMin,
		AlternateIcao:           s.AlternateICAO,
		RegistrationId:          uuidPtrToOpenAPI(s.RegistrationID),
		Registration:            s.Registration,
		Keep:                    s.Keep,
		KeepUntil:               s.KeepUntil,
		BriefedSnapshotId:       uuidPtrToOpenAPI(s.BriefedSnapshotID),
		BriefedAt:               s.BriefedAt,
		CreatedAt:               s.CreatedAt,
		UpdatedAt:               s.UpdatedAt,
		LatestSnapshotId:        uuidPtrToOpenAPI(s.LatestSnapshotID),
		LatestSnapshotCreatedAt: s.LatestSnapshotCreatedAt,
		Overall:                 mapAPIDirectionPtr(s.Overall),
		AutoDirection:           mapAPIDirectionPtr(s.AutoDirection),
		OldestInputAt:           s.OldestInputAt,
		EarliestGreenStaleAt:    s.EarliestGreenStaleAt,
		HasExceedsRed:           s.HasExceedsRed,
	}
}

func mapAPIFlightDetail(d briefing.FlightDetail) FlightDetail {
	var latest *BriefingSnapshotDetail
	if d.LatestSnapshot != nil {
		mapped := mapAPISnapshotDetail(*d.LatestSnapshot)
		latest = &mapped
	}
	changes := make([]SnapshotChangeItem, 0, len(d.ChangeSinceMark))
	for _, ch := range d.ChangeSinceMark {
		changes = append(changes, SnapshotChangeItem{
			Subject:   ch.Subject,
			CheckCode: ch.CheckCode,
			Label:     ch.Label,
			From:      ch.From,
			To:        ch.To,
		})
	}
	f := d.Flight
	return FlightDetail{
		Id:                f.ID,
		Title:             f.Title,
		RouteId:           uuidPtrToOpenAPI(f.RouteID),
		TargetAerodrome:   f.TargetAerodrome,
		EtdUtc:            f.ETDUTC,
		EtdBeforeMin:      f.ETDBeforeMin,
		EtdAfterMin:       f.ETDAfterMin,
		AlternateIcao:     f.AlternateICAO,
		RegistrationId:    uuidPtrToOpenAPI(f.RegistrationID),
		Registration:      f.Registration,
		Keep:              f.Keep,
		KeepUntil:         f.KeepUntil,
		BriefedSnapshotId: uuidPtrToOpenAPI(f.BriefedSnapshotID),
		BriefedAt:         f.BriefedAt,
		CreatedAt:         f.CreatedAt,
		UpdatedAt:         f.UpdatedAt,
		LatestSnapshot:    latest,
		ChangeSinceMark:   changes,
	}
}

func mapAPISnapshotDetail(s briefing.SnapshotDetail) BriefingSnapshotDetail {
	missing := make([]InputsStatusMissingItem, 0, len(s.InputsStatus.MissingInputs))
	for _, m := range s.InputsStatus.MissingInputs {
		missing = append(missing, InputsStatusMissingItem{
			Subject:    m.Subject,
			Source:     m.Source,
			Status:     InputStatus(m.Status),
			ExpectedAt: m.ExpectedAt,
			Substitute: m.Substitute,
		})
	}

	notChecked := make([]NotCheckedItem, 0, len(s.NotChecked))
	for _, nc := range s.NotChecked {
		notChecked = append(notChecked, NotCheckedItem{
			Item:       nc.Item,
			Reason:     NotCheckedReason(nc.Reason),
			ResolvesAt: nc.ResolvesAt,
		})
	}

	var flightParams *map[string]any
	if s.FlightParams != nil {
		fp := s.FlightParams
		flightParams = &fp
	}
	var computed *map[string]any
	if s.Computed != nil {
		cp := s.Computed
		computed = &cp
	}

	return BriefingSnapshotDetail{
		Id:            s.ID,
		CreatedAt:     s.CreatedAt,
		Trigger:       SnapshotTrigger(s.Trigger),
		Overall:       mapAPIDirection(s.Overall),
		AutoDirection: mapAPIDirection(s.AutoDirection),
		InputsStatus: InputsStatus{
			DegradedChecks:  s.InputsStatus.DegradedChecks,
			MissingInputs:   missing,
			LaterPhaseCount: s.InputsStatus.LaterPhaseCount,
			Summary:         s.InputsStatus.Summary,
		},
		FlightParams:  flightParams,
		Computed:      computed,
		OldestInputAt: s.OldestInputAt,
		Inputs:        mapAPISnapshotInputs(s.Inputs),
		Findings:      mapAPIFindings(s.Findings),
		NotChecked:    notChecked,
		References:    mapAPISnapshotReferences(s.References),
	}
}

func mapAPISnapshotInputs(src []briefing.SnapshotInput) []SnapshotInput {
	inputs := make([]SnapshotInput, 0, len(src))
	for _, inp := range src {
		var cat *StationCategory
		if inp.StationCategory != nil {
			c := StationCategory(*inp.StationCategory)
			cat = &c
		}
		fetched := inp.FetchedAt
		inputs = append(inputs, SnapshotInput{
			Id:              inp.ID,
			Source:          inp.Source,
			Subject:         inp.Subject,
			StationIcao:     inp.StationICAO,
			StationCategory: cat,
			Status:          InputStatus(inp.Status),
			IssuedAt:        inp.IssuedAt,
			ValidFrom:       inp.ValidFrom,
			ValidTo:         inp.ValidTo,
			FetchedAt:       &fetched,
			ExpectedAt:      inp.ExpectedAt,
			DistanceNm:      inp.DistanceNM,
			BearingDeg:      inp.BearingDeg,
			ElevDiffFt:      inp.ElevDiffFt,
			Payload:         inp.Payload,
		})
	}
	return inputs
}

func mapAPIFindings(src []briefing.Finding) []Finding {
	findings := make([]Finding, 0, len(src))
	for _, f := range src {
		var rating *Rating
		if f.Rating != nil {
			r := Rating(*f.Rating)
			rating = &r
		}
		var subType *RatingSubType
		if f.SubType != nil {
			st := RatingSubType(*f.SubType)
			subType = &st
		}
		var basis *FindingBasis
		if f.Basis != nil {
			b := FindingBasis(*f.Basis)
			basis = &b
		}
		ids := make([]openapi_types.UUID, 0, len(f.InputIDs))
		ids = append(ids, f.InputIDs...)
		findings = append(findings, Finding{
			Id:         f.ID,
			Kind:       FindingKind(f.Kind),
			CheckCode:  f.CheckCode,
			NoteId:     f.NoteID,
			Subject:    f.Subject,
			Rating:     rating,
			SubType:    subType,
			Basis:      basis,
			ExceedsRed: f.ExceedsRed,
			Reason:     f.Reason,
			Values:     mapAPIFindingValues(f.Values),
			StaleAt:    f.StaleAt,
			InputIds:   ids,
		})
	}
	return findings
}

func mapAPIFindingValues(src map[string]any) *Finding_Values {
	if src == nil {
		return nil
	}
	fv := &Finding_Values{
		AdditionalProperties: make(map[string]any, len(src)),
	}
	for k, v := range src {
		if k == "ceiling_state" {
			if s, ok := v.(string); ok {
				cs := CeilingState(s)
				if cs.Valid() {
					fv.CeilingState = &cs
					continue
				}
			}
		}
		fv.AdditionalProperties[k] = v
	}
	return fv
}

func mapAPISnapshotReferences(src []briefing.SnapshotReference) []SnapshotReference {
	refs := make([]SnapshotReference, 0, len(src))
	for _, ref := range src {
		label := ref.Label
		hash := ref.Hash
		refs = append(refs, SnapshotReference{
			Kind:       ref.Kind,
			RefId:      uuidPtrToOpenAPI(ref.RefID),
			Edition:    ref.Edition,
			ValidFrom:  toDatePtr(ref.ValidFrom),
			ValidTo:    toDatePtr(ref.ValidTo),
			Hash:       &hash,
			Unverified: ref.Unverified,
			Label:      &label,
		})
	}
	return refs
}
