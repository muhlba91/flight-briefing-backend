package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// PreviewRoute reads a SkyDemon route and returns its distances and still air times without storing anything.
// ctx: The request context.
// request: The route files and the values which replace those of the files.
func (h Handler) PreviewRoute(
	ctx context.Context,
	request PreviewRouteRequestObject,
) (PreviewRouteResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return PreviewRoute401JSONResponse(statusError(http.StatusUnauthorized)), nil
	}
	if request.Body == nil {
		return PreviewRoute400JSONResponse{
			ErrorResponseJSONResponse: statusErrorResp(http.StatusBadRequest),
		}, nil
	}
	if h.briefing == nil {
		return PreviewRoutedefaultJSONResponse{
			Body:       statusError(http.StatusServiceUnavailable),
			StatusCode: http.StatusServiceUnavailable,
		}, nil
	}

	preview, err := h.briefing.PreviewRoute(ctx, sess.UserID, briefing.RoutePreviewParams{
		FlightPlanXML:  request.Body.FlightplanXml,
		GPXXML:         request.Body.GpxXml,
		RegistrationID: openAPIUUIDPtrToStd(request.Body.RegistrationId),
		ETDUTC:         request.Body.EtdUtc,
		AlternateICAO:  request.Body.AlternateIcao.Value,
	})
	if err != nil {
		var invalid *briefing.ValidationError
		switch {
		case errors.As(err, &invalid):
			return PreviewRoute422JSONResponse{
				ValidationErrorResponseJSONResponse: validationError(invalid.Messages),
			}, nil
		case errors.Is(err, briefing.ErrRegistrationNotFound):
			return PreviewRoute404JSONResponse(codedError(http.StatusNotFound, ErrorCodeRegistrationNotFound)), nil
		case errors.Is(err, briefing.ErrInactiveRegistration):
			return PreviewRoute422JSONResponse{
				ValidationErrorResponseJSONResponse: inactiveRegistrationValidationError(),
			}, nil
		}
		h.log().ErrorContext(ctx, "failed to preview route", slog.Any(logging.KeyError, err))
		return PreviewRoutedefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}
	return PreviewRoute200JSONResponse(mapAPIRoutePreview(preview)), nil
}

func mapAPIRoutePreview(p briefing.RoutePreview) RoutePreview {
	points := make([]RoutePoint, 0, len(p.Points))
	for _, point := range p.Points {
		points = append(points, RoutePoint{
			Seq:           point.Seq,
			Name:          point.Name,
			Code:          point.Code,
			Icao:          point.ICAO,
			Lat:           point.Lat,
			Lon:           point.Lon,
			Kind:          RoutePointKind(point.Kind),
			ReferenceData: point.ReferenceData,
		})
	}
	legs := make([]RouteLeg, 0, len(p.Legs))
	for _, leg := range p.Legs {
		var source *RouteTASSource
		if leg.TASSource != nil {
			s := RouteTASSource(*leg.TASSource)
			source = &s
		}
		legs = append(legs, RouteLeg{
			Seq:         leg.Seq,
			AltitudeFt:  leg.AltitudeFt,
			AltitudeRef: RouteAltitudeRef(leg.AltitudeRef),
			DistanceNm:  leg.DistanceNM,
			CourseDeg:   leg.CourseDeg,
			TasKt:       leg.TASKt,
			TasSource:   source,
			EteMin:      leg.ETEMin,
		})
	}
	warnings := make([]RouteWarning, 0, len(p.Warnings))
	for _, w := range p.Warnings {
		warnings = append(warnings, RouteWarning{Code: RouteWarningCode(w.Code), Message: w.Message})
	}

	out := RoutePreview{
		Name:         p.Name,
		NameFromFile: p.NameFromFile,
		Points:       points,
		Legs:         legs,
		Departure:    points[0],
		Destination:  points[len(points)-1],
		Totals: RouteTotals{
			DistanceNm:          p.Totals.DistanceNM,
			EteMin:              p.Totals.ETEMin,
			EtaUtc:              p.Totals.ETAUTC,
			EtaBasis:            RouteEtaBasisStillAir,
			AlternateDistanceNm: p.Totals.AlternateDistanceNM,
			AlternateEteMin:     p.Totals.AlternateETEMin,
			AlternateEtaUtc:     p.Totals.AlternateETAUTC,
		},
		EtdUtc:            p.ETDUTC,
		FileEtdUtc:        p.FileETDUTC,
		FileRegistration:  p.FileRegistration,
		FileCruiseSetting: p.FileCruiseSetting,
		Warnings:          warnings,
	}
	if a := p.Alternate; a != nil {
		out.Alternate = &RouteAlternate{
			Name: a.Name, Icao: a.ICAO, Lat: a.Lat, Lon: a.Lon, ReferenceData: a.ReferenceData,
		}
	}
	if a := p.Aircraft; a != nil {
		out.Aircraft = &RouteAircraft{
			RegistrationId: a.RegistrationID,
			Registration:   a.Registration,
			TypeCode:       a.TypeCode,
			Source:         RouteAircraftSource(a.Source),
			Unverified:     a.Unverified,
		}
	}
	return out
}
