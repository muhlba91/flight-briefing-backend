package api

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

const statusCacheControl = "private, no-cache"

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
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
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

// ListFlights lists the authenticated user's flights with their latest snapshot summary and newest job.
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

	rows, more, err := h.briefing.ListFlights(ctx, sess.UserID, request.Params.Limit)
	if err != nil {
		var valErr *briefing.ValidationError
		if errors.As(err, &valErr) {
			return ListFlights422JSONResponse{
				ValidationErrorResponseJSONResponse: validationError(valErr.Messages),
			}, nil
		}
		h.log().ErrorContext(ctx, "failed to list flights", slog.Any(logging.KeyError, err))
		return ListFlightsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	items := make([]FlightSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapAPIFlightSummary(r))
	}
	return ListFlights200JSONResponse{Items: items, HasMore: more}, nil
}

// CreateFlight creates a quick-check or route flight and queues its first briefing job.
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
	if h.jobs == nil {
		return CreateFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, err := h.createFlight(ctx, sess.UserID, *request.Body)
	if err != nil {
		return h.mapCreateFlightError(ctx, err), nil
	}
	return CreateFlight202JSONResponse{Flight: mapAPIFlightDetail(detail)}, nil
}

func (h Handler) createFlight(
	ctx context.Context,
	userID uuid.UUID,
	body CreateFlightRequest,
) (briefing.FlightDetail, error) {
	if body.FlightplanXml == nil && body.GpxXml == nil {
		return h.jobs.CreateQuickCheck(ctx, userID, briefing.CreateQuickCheckParams{
			TargetAerodrome: body.TargetAerodrome,
			ETDUTC:          body.EtdUtc,
			ETDBeforeMin:    body.EtdBeforeMin,
			ETDAfterMin:     body.EtdAfterMin,
			RegistrationID:  openAPIUUIDPtrToStd(body.RegistrationId),
			AlternateICAO:   body.AlternateIcao.Value,
			PerfOptions:     (*briefing.PerfOptions)(body.PerfOptions),
			Title:           body.Title,
			Description:     body.Description,

			LastPoint:         (*string)(body.LastPoint),
			MissingAltitudeFt: body.MissingAltitudeFt,
		})
	}
	var gpx string
	if body.GpxXml != nil {
		gpx = *body.GpxXml
	}
	return h.jobs.CreateRouteFlight(ctx, userID, briefing.CreateRouteFlightParams{
		Route: briefing.RoutePreviewParams{
			GPXXML:            gpx,
			FlightPlanXML:     body.FlightplanXml,
			LastPoint:         (*string)(body.LastPoint),
			MissingAltitudeFt: body.MissingAltitudeFt,
			RegistrationID:    openAPIUUIDPtrToStd(body.RegistrationId),
			AlternateICAO:     body.AlternateIcao.Value,
			PerfOptions:       (*briefing.PerfOptions)(body.PerfOptions),
		},
		TargetAerodrome: body.TargetAerodrome,
		ETDUTC:          body.EtdUtc,
		ETDBeforeMin:    body.EtdBeforeMin,
		ETDAfterMin:     body.EtdAfterMin,
		Title:           body.Title,
		Description:     body.Description,
	})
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
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return GetFlight200JSONResponse(mapAPIFlightDetail(detail)), nil
}

// UpdateFlight changes a flight and queues a briefing job when its departure time, aircraft, alternate or cruise
// settings change.
// ctx: The request context.
// request: The target flight UUID and the changed values.
func (h Handler) UpdateFlight(
	ctx context.Context,
	request UpdateFlightRequestObject,
) (UpdateFlightResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return UpdateFlight401JSONResponse(statusError(http.StatusUnauthorized)), nil
	}
	if request.Body == nil {
		return UpdateFlight400JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusBadRequest),
		}, nil
	}
	if h.jobs == nil {
		return UpdateFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, err := h.jobs.UpdateFlight(ctx, sess.UserID, request.Id, briefing.UpdateFlightParams{
		Title:           request.Body.Title.Value,
		Description:     request.Body.Description.Value,
		ETDUTC:          request.Body.EtdUtc.Value,
		SetRegistration: request.Body.RegistrationId.Set,
		RegistrationID:  openAPIUUIDPtrToStd(request.Body.RegistrationId.Value),
		AlternateICAO:   request.Body.AlternateIcao.Value,
		SetPerfOptions:  request.Body.PerfOptions.Set,
		PerfOptions:     (*briefing.PerfOptions)(request.Body.PerfOptions.Value),
	})
	if err != nil {
		return h.mapUpdateFlightError(ctx, err), nil
	}
	return UpdateFlight200JSONResponse(mapAPIFlightDetail(detail)), nil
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
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return DeleteFlight204Response{}, nil
}

// RefreshFlight queues a briefing job which re-fetches the weather of a flight, or returns the active one.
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
	if h.jobs == nil {
		return RefreshFlightdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	detail, existing, err := h.jobs.RefreshFlight(ctx, sess.UserID, request.Id)
	if err != nil {
		return h.mapRefreshFlightError(ctx, err), nil
	}
	return RefreshFlight202JSONResponse{Flight: mapAPIFlightDetail(detail), AlreadyRunning: existing}, nil
}

// GetBriefingStatus returns the state and progress of the newest briefing job of a flight.
// ctx: The request context.
// request: The target flight UUID and the optional If-None-Match header.
func (h Handler) GetBriefingStatus(
	ctx context.Context,
	request GetBriefingStatusRequestObject,
) (GetBriefingStatusResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetBriefingStatus401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return GetBriefingStatusdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	status, err := h.briefing.GetBriefingStatus(ctx, sess.UserID, request.Id)
	if err != nil {
		if errors.Is(err, briefing.ErrFlightNotFound) {
			return GetBriefingStatus404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to get briefing status", slog.Any(logging.KeyError, err))
		return GetBriefingStatusdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	etag := `"` + strconv.FormatInt(status.Sequence, 10) + `"`
	if request.Params.IfNoneMatch != nil && matchesETag(*request.Params.IfNoneMatch, etag) {
		return GetBriefingStatus304Response{
			Headers: GetBriefingStatus304ResponseHeaders{CacheControl: statusCacheControl, ETag: etag},
		}, nil
	}
	return GetBriefingStatus200JSONResponse{
		Body:    mapAPIBriefingStatus(status),
		Headers: GetBriefingStatus200ResponseHeaders{CacheControl: statusCacheControl, ETag: etag},
	}, nil
}

// CancelBriefingJob cancels one briefing job of a flight and returns the current status. A job which already
// ended is left alone.
// ctx: The request context.
// request: The flight and job UUIDs.
func (h Handler) CancelBriefingJob(
	ctx context.Context,
	request CancelBriefingJobRequestObject,
) (CancelBriefingJobResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return CancelBriefingJob401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil || h.jobs == nil {
		return CancelBriefingJobdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	err := h.jobs.CancelJob(ctx, sess.UserID, request.Id, request.JobId)
	if errors.Is(err, briefing.ErrJobNotFound) {
		err = h.briefing.CheckBriefingJob(ctx, sess.UserID, request.Id, request.JobId)
	}
	var status briefing.Status
	if err == nil {
		status, err = h.briefing.GetBriefingStatus(ctx, sess.UserID, request.Id)
	}
	if err != nil {
		if errors.Is(err, briefing.ErrJobNotFound) || errors.Is(err, briefing.ErrFlightNotFound) {
			return CancelBriefingJob404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to cancel briefing job", slog.Any(logging.KeyError, err))
		return CancelBriefingJobdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return CancelBriefingJob200JSONResponse(mapAPIBriefingStatus(status)), nil
}

// ListBriefingJobs lists the authenticated user's briefing jobs, newest first.
// ctx: The request context.
// request: Optional limit query parameter.
func (h Handler) ListBriefingJobs(
	ctx context.Context,
	request ListBriefingJobsRequestObject,
) (ListBriefingJobsResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return ListBriefingJobs401JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized),
		}, nil
	}
	if h.briefing == nil {
		return ListBriefingJobsdefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	jobs, more, err := h.briefing.ListBriefingJobs(ctx, sess.UserID, request.Params.Limit)
	if err != nil {
		var valErr *briefing.ValidationError
		if errors.As(err, &valErr) {
			return ListBriefingJobs422JSONResponse{
				ValidationErrorResponseJSONResponse: validationError(valErr.Messages),
			}, nil
		}
		h.log().ErrorContext(ctx, "failed to list briefing jobs", slog.Any(logging.KeyError, err))
		return ListBriefingJobsdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}

	items := make([]BriefingJobListItem, 0, len(jobs))
	for _, j := range jobs {
		items = append(items, BriefingJobListItem{
			Flight: BriefingJobFlight{
				Id:              j.Flight.ID,
				Title:           j.Flight.Title,
				TargetAerodrome: j.Flight.TargetAerodrome,
				Departure:       mapAPIRouteEnd(j.Flight.Departure),
				Destination:     mapAPIRouteEnd(j.Flight.Destination),
				EtdUtc:          j.Flight.ETDUTC.UTC(),
				VersionFloor:    j.Flight.VersionFloor,
			},
			Job:         *mapAPIBriefingJob(&j.Job),
			Attempt:     j.Attempt,
			RetainUntil: utcPtr(j.RetainUntil),
		})
	}
	return ListBriefingJobs200JSONResponse{Items: items, HasMore: more}, nil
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
		if errors.Is(err, briefing.ErrFlightNotFound) {
			return MarkFlightBriefed404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		if errors.Is(err, briefing.ErrSnapshotNotFound) {
			return MarkFlightBriefed404JSONResponse(
				codedError(http.StatusNotFound, ErrorCodeSnapshotNotFound),
			), nil
		}
		if errors.Is(err, briefing.ErrNoSnapshot) {
			return MarkFlightBriefed409JSONResponse(codedError(http.StatusConflict, ErrorCodeNoSnapshot)), nil
		}
		h.log().ErrorContext(ctx, "failed to mark flight briefed", slog.Any(logging.KeyError, err))
		return MarkFlightBriefeddefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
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
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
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
	if errors.Is(err, briefing.ErrAerodromeNotFound) {
		return CreateFlight404JSONResponse(codedError(http.StatusNotFound, ErrorCodeAerodromeNotFound))
	}
	if errors.Is(err, briefing.ErrRegistrationNotFound) {
		return CreateFlight404JSONResponse(codedError(http.StatusNotFound, ErrorCodeRegistrationNotFound))
	}
	if errors.Is(err, briefing.ErrNoReferenceData) {
		return CreateFlight503JSONResponse{BriefingUnavailableResponseJSONResponse: noReferenceDataResponse()}
	}
	var retry *briefing.RetryLaterError
	if errors.As(err, &retry) {
		return CreateFlight503JSONResponse{BriefingUnavailableResponseJSONResponse: queueFullResponse(retry)}
	}
	h.log().ErrorContext(ctx, "failed to create flight", slog.Any(logging.KeyError, err))
	return CreateFlightdefaultJSONResponse{
		Body:       statusError(failureStatus(err)),
		StatusCode: failureStatus(err),
	}
}

func (h Handler) mapUpdateFlightError(ctx context.Context, err error) UpdateFlightResponseObject {
	var invalid *briefing.ValidationError
	if errors.As(err, &invalid) {
		return UpdateFlight422JSONResponse{
			ValidationErrorResponseJSONResponse: validationError(invalid.Messages),
		}
	}
	if errors.Is(err, briefing.ErrInactiveRegistration) {
		return UpdateFlight422JSONResponse{
			ValidationErrorResponseJSONResponse: inactiveRegistrationValidationError(),
		}
	}
	if errors.Is(err, briefing.ErrFlightNotFound) {
		return UpdateFlight404JSONResponse(statusError(http.StatusNotFound))
	}
	if errors.Is(err, briefing.ErrAerodromeNotFound) {
		return UpdateFlight404JSONResponse(codedError(http.StatusNotFound, ErrorCodeAerodromeNotFound))
	}
	if errors.Is(err, briefing.ErrRegistrationNotFound) {
		return UpdateFlight404JSONResponse(codedError(http.StatusNotFound, ErrorCodeRegistrationNotFound))
	}
	if errors.Is(err, briefing.ErrNoReferenceData) {
		return UpdateFlight503JSONResponse{BriefingUnavailableResponseJSONResponse: noReferenceDataResponse()}
	}
	var retry *briefing.RetryLaterError
	if errors.As(err, &retry) {
		return UpdateFlight503JSONResponse{BriefingUnavailableResponseJSONResponse: queueFullResponse(retry)}
	}
	h.log().ErrorContext(ctx, "failed to update flight", slog.Any(logging.KeyError, err))
	return UpdateFlightdefaultJSONResponse{
		Body:       statusError(failureStatus(err)),
		StatusCode: failureStatus(err),
	}
}

func queueFullResponse(retry *briefing.RetryLaterError) BriefingUnavailableResponseJSONResponse {
	return BriefingUnavailableResponseJSONResponse{
		Body:    codedError(http.StatusServiceUnavailable, ErrorCodeBriefingQueueFull),
		Headers: BriefingUnavailableResponseResponseHeaders{RetryAfter: new(retryAfterSeconds(retry.After))},
	}
}

// noReferenceDataResponse names no wait, as only an import of reference data helps.
func noReferenceDataResponse() BriefingUnavailableResponseJSONResponse {
	return BriefingUnavailableResponseJSONResponse{
		Body: codedError(http.StatusServiceUnavailable, ErrorCodeReferenceDataMissing),
	}
}

// retryAfterSeconds rounds up, so that a client which waits that long is not rejected again.
func retryAfterSeconds(after time.Duration) int {
	return max(1, int(math.Ceil(after.Seconds())))
}

// matchesETag reports whether an If-None-Match value names etag, by the weak comparison of RFC 9110.
func matchesETag(header, etag string) bool {
	if strings.TrimSpace(header) == "*" {
		return true
	}
	for candidate := range strings.SplitSeq(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(candidate), "W/") == etag {
			return true
		}
	}
	return false
}

func mapAPIBriefingStatus(s briefing.Status) BriefingStatus {
	return BriefingStatus{
		FlightId:         s.FlightID,
		LatestSnapshotId: uuidPtrToOpenAPI(s.LatestSnapshotID),
		Refreshing:       s.Refreshing,
		RefreshFailed:    s.RefreshFailed,
		RefreshFailure:   mapAPIRefreshFailure(s.RefreshFailure),
		BriefingSequence: s.Sequence,
		VersionFloor:     s.VersionFloor,
		BriefingJob:      mapAPIBriefingJob(s.Job),
	}
}

func mapAPIBriefingJob(j *briefing.Job) *BriefingJob {
	if j == nil {
		return nil
	}
	var errorCode *BriefingJobErrorCode
	if j.ErrorCode != nil {
		code := BriefingJobErrorCode(*j.ErrorCode)
		errorCode = &code
	}
	stations := make([]BriefingStationProgress, 0, len(j.Progress.Stations))
	for _, st := range j.Progress.Stations {
		stations = append(stations, BriefingStationProgress{Icao: st.ICAO, Status: BriefingStationStatus(st.Status)})
	}
	return &BriefingJob{
		Id:         j.ID,
		Trigger:    SnapshotTrigger(j.Trigger),
		State:      BriefingJobState(j.State),
		ErrorCode:  errorCode,
		EnqueuedAt: j.EnqueuedAt.UTC(),
		StartedAt:  utcPtr(j.StartedAt),
		FinishedAt: utcPtr(j.FinishedAt),
		ExpiresAt:  j.ExpiresAt.UTC(),
		Progress: BriefingJobProgress{
			Stage:    BriefingJobStage(j.Progress.Stage),
			Stations: stations,
		},
	}
}

func mapAPIRefreshFailure(f *briefing.RefreshFailure) *RefreshFailure {
	if f == nil {
		return nil
	}
	mapped := RefreshFailure{FailedAt: f.FailedAt.UTC()}
	if f.ErrorCode != nil {
		mapped.ErrorCode = new(BriefingJobErrorCode(*f.ErrorCode))
	}
	return &mapped
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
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
		Departure:               mapAPIRouteEnd(s.Departure),
		Destination:             mapAPIRouteEnd(s.Destination),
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
		EarliestStaleAt:         s.EarliestStaleAt,
		CheckedInTime:           s.CheckedInTime,
		HasExceedsRed:           s.HasExceedsRed,
		BriefingJob:             mapAPIBriefingJob(s.Job),
		Refreshing:              s.Refreshing,
		RefreshFailed:           s.RefreshFailed,
		RefreshFailure:          mapAPIRefreshFailure(s.RefreshFailure),
		BriefingSequence:        s.Sequence,
		VersionFloor:            s.VersionFloor,
		ChangedProfiles:         mapAPIChangedProfiles(s.ChangedProfiles),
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
			Subject:     ch.Subject,
			SubjectRole: mapAPISubjectRole(ch.SubjectRole),
			CheckCode:   ch.CheckCode,
			Label:       ch.Label,
			From:        ch.From,
			To:          ch.To,
		})
	}
	f := d.Flight
	return FlightDetail{
		Id:                f.ID,
		Title:             f.Title,
		Description:       d.Description,
		RouteId:           uuidPtrToOpenAPI(f.RouteID),
		TargetAerodrome:   f.TargetAerodrome,
		Departure:         mapAPIRouteEnd(f.Departure),
		Destination:       mapAPIRouteEnd(f.Destination),
		Route:             mapAPIFlightRoute(d.Route),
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
		BriefingJob:       mapAPIBriefingJob(f.Job),
		Refreshing:        f.Refreshing,
		RefreshFailed:     f.RefreshFailed,
		RefreshFailure:    mapAPIRefreshFailure(f.RefreshFailure),
		BriefingSequence:  f.Sequence,
		VersionFloor:      f.VersionFloor,
		ChangedProfiles:   mapAPIChangedProfiles(f.ChangedProfiles),
	}
}

func mapAPIChangedProfiles(changed []string) []ChangedProfile {
	mapped := make([]ChangedProfile, 0, len(changed))
	for _, c := range changed {
		mapped = append(mapped, ChangedProfile(c))
	}
	return mapped
}

func mapAPISnapshotDetail(s briefing.SnapshotDetail) BriefingSnapshotDetail {
	missing := make([]InputsStatusMissingItem, 0, len(s.InputsStatus.MissingInputs))
	for _, m := range s.InputsStatus.MissingInputs {
		missing = append(missing, InputsStatusMissingItem{
			Subject:     m.Subject,
			Source:      m.Source,
			SubjectRole: mapAPISubjectRole(m.SubjectRole),
			Status:      InputStatus(m.Status),
			ExpectedAt:  m.ExpectedAt,
			Substitute:  m.Substitute,
		})
	}

	notChecked := make([]NotCheckedItem, 0, len(s.NotChecked))
	for _, nc := range s.NotChecked {
		notChecked = append(notChecked, NotCheckedItem{
			Item:        nc.Item,
			Subject:     nc.Subject,
			SubjectRole: mapAPISubjectRole(nc.SubjectRole),
			Reason:      NotCheckedReason(nc.Reason),
			ResolvesAt:  nc.ResolvesAt,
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

	aerodromes, deciding := mapAPISnapshotAerodromes(s)
	return BriefingSnapshotDetail{
		CheckedInTime: s.CheckedInTime,
		Aerodromes:    aerodromes,
		Deciding:      deciding,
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
		Sources:       mapAPIDataSources(s.Sources),
	}
}

func mapAPIDataSources(src []briefing.DataSource) []DataSource {
	out := make([]DataSource, 0, len(src))
	for _, s := range src {
		products := make([]DataSourceProducts, 0, len(s.Products))
		for _, p := range s.Products {
			products = append(products, DataSourceProducts(p))
		}
		out = append(out, DataSource{
			Kind:      DataSourceKind(s.Kind),
			Name:      s.Name,
			Url:       s.URL,
			Products:  products,
			FetchedAt: s.FetchedAt,
			Edition:   s.Edition,
		})
	}
	return out
}

func mapAPISubjectRole(role *string) *SubjectRole {
	if role == nil {
		return nil
	}
	mapped := SubjectRole(*role)
	return &mapped
}

// mapAPISnapshotAerodromes returns nil for a quick check, which has no list of aerodromes.
func mapAPISnapshotAerodromes(s briefing.SnapshotDetail) (*[]SnapshotAerodrome, *DecidingAerodrome) {
	if len(s.Aerodromes) == 0 {
		return nil, nil
	}
	aerodromes := make([]SnapshotAerodrome, 0, len(s.Aerodromes))
	for _, ad := range s.Aerodromes {
		aerodromes = append(aerodromes, SnapshotAerodrome{
			Role:          SubjectRole(ad.Role),
			Subject:       ad.Subject,
			Name:          ad.Name,
			ReferenceData: ad.ReferenceData,
			TimeUtc:       ad.TimeUTC,
			WindowStart:   ad.WindowStart,
			WindowEnd:     ad.WindowEnd,
			Rating:        mapAPIDirection(ad.Rating),
		})
	}
	var deciding *DecidingAerodrome
	if s.Deciding != nil {
		deciding = &DecidingAerodrome{Role: SubjectRole(s.Deciding.Role), Subject: s.Deciding.Subject}
	}
	return &aerodromes, deciding
}

// optionalTrue leaves a false flag out of an answer.
func optionalTrue(flag bool) *bool {
	if !flag {
		return nil
	}
	return &flag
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
			SubjectRole:     mapAPISubjectRole(inp.SubjectRole),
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
			CarriedOver:     optionalTrue(inp.CarriedOver),
			Held:            optionalTrue(inp.Held),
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
			Id:          f.ID,
			Kind:        FindingKind(f.Kind),
			CheckCode:   f.CheckCode,
			NoteId:      f.NoteID,
			Subject:     f.Subject,
			SubjectRole: mapAPISubjectRole(f.SubjectRole),
			Rating:      rating,
			SubType:     subType,
			Basis:       basis,
			ExceedsRed:  f.ExceedsRed,
			Reason:      f.Reason,
			Values:      mapAPIFindingValues(f.Values),
			StaleAt:     f.StaleAt,
			InputIds:    ids,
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

func (h Handler) mapRefreshFlightError(ctx context.Context, err error) RefreshFlightResponseObject {
	var retry *briefing.RetryLaterError
	if errors.As(err, &retry) {
		if errors.Is(err, briefing.ErrRefreshCooldown) {
			return RefreshFlight429JSONResponse{
				RefreshCooldownResponseJSONResponse: RefreshCooldownResponseJSONResponse{
					Body:    codedError(http.StatusTooManyRequests, ErrorCodeRefreshCooldown),
					Headers: RefreshCooldownResponseResponseHeaders{RetryAfter: retryAfterSeconds(retry.After)},
				},
			}
		}
		return RefreshFlight503JSONResponse{BriefingUnavailableResponseJSONResponse: queueFullResponse(retry)}
	}
	if errors.Is(err, briefing.ErrNoReferenceData) {
		return RefreshFlight503JSONResponse{BriefingUnavailableResponseJSONResponse: noReferenceDataResponse()}
	}
	if errors.Is(err, briefing.ErrFlightNotFound) || errors.Is(err, briefing.ErrAerodromeNotFound) {
		return RefreshFlight404JSONResponse(statusError(http.StatusNotFound))
	}
	h.log().ErrorContext(ctx, "failed to refresh flight", slog.Any(logging.KeyError, err))
	return RefreshFlightdefaultJSONResponse{
		Body:       statusError(failureStatus(err)),
		StatusCode: failureStatus(err),
	}
}
