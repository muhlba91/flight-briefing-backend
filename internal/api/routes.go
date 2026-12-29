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
		GPXXML:            request.Body.GpxXml,
		FlightPlanXML:     request.Body.FlightplanXml,
		LastPoint:         (*string)(request.Body.LastPoint),
		MissingAltitudeFt: request.Body.MissingAltitudeFt,
		RegistrationID:    openAPIUUIDPtrToStd(request.Body.RegistrationId),
		ETDUTC:            request.Body.EtdUtc,
		AlternateICAO:     request.Body.AlternateIcao.Value,
		PerfOptions:       (*briefing.PerfOptions)(request.Body.PerfOptions),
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
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
		}, nil
	}
	return PreviewRoute200JSONResponse(mapAPIRoutePreview(preview)), nil
}

func mapAPIRoutePoints(src []briefing.RoutePoint) []RoutePoint {
	points := make([]RoutePoint, 0, len(src))
	for _, point := range src {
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
	return points
}

func mapAPIRouteLegs(src []briefing.RouteLeg) []RouteLeg {
	legs := make([]RouteLeg, 0, len(src))
	for _, leg := range src {
		var source *RouteTASSource
		if leg.TASSource != nil {
			s := RouteTASSource(*leg.TASSource)
			source = &s
		}
		legs = append(legs, RouteLeg{
			Seq:           leg.Seq,
			AltitudeFt:    leg.AltitudeFt,
			AltitudeTyped: leg.AltitudeTyped,
			AltitudeRef:   RouteAltitudeRef(leg.AltitudeRef),
			DistanceNm:    leg.DistanceNM,
			CourseDeg:     leg.CourseDeg,
			TasKt:         leg.TASKt,
			TasSource:     source,
			EteMin:        leg.ETEMin,
		})
	}
	return legs
}

func mapAPIRouteTotals(t briefing.RouteTotals) RouteTotals {
	return RouteTotals{
		DistanceNm:          t.DistanceNM,
		EteMin:              t.ETEMin,
		EtaUtc:              t.ETAUTC,
		EtaBasis:            RouteEtaBasisStillAir,
		AlternateDistanceNm: t.AlternateDistanceNM,
		AlternateEteMin:     t.AlternateETEMin,
		AlternateEtaUtc:     t.AlternateETAUTC,
	}
}

func mapAPIRouteAlternate(a *briefing.RouteAlternate) *RouteAlternate {
	if a == nil {
		return nil
	}
	return &RouteAlternate{Name: a.Name, Icao: a.ICAO, Lat: a.Lat, Lon: a.Lon, ReferenceData: a.ReferenceData}
}

func mapAPIRouteWarnings(src []briefing.RouteWarning) []RouteWarning {
	warnings := make([]RouteWarning, 0, len(src))
	for _, w := range src {
		warnings = append(warnings, RouteWarning{Code: RouteWarningCode(w.Code), Message: w.Message})
	}
	return warnings
}

func mapAPIFlightRoute(r *briefing.RoutePreview) *FlightRoute {
	if r == nil {
		return nil
	}
	return &FlightRoute{
		PerfOptions: (*PerfOptions)(r.PerfOptions),
		Warnings:    mapAPIRouteWarnings(r.Warnings),
		Name:        r.Name,
		Points:      mapAPIRoutePoints(r.Points),
		Legs:        mapAPIRouteLegs(r.Legs),
		Totals:      mapAPIRouteTotals(r.Totals),
		Alternate:   mapAPIRouteAlternate(r.Alternate),
	}
}

func mapAPIRouteEnd(e *briefing.RouteEnd) *RouteEnd {
	if e == nil {
		return nil
	}
	return &RouteEnd{Icao: e.ICAO, Name: e.Name, Lat: e.Lat, Lon: e.Lon}
}

func mapAPIRoutePreview(p briefing.RoutePreview) RoutePreview {
	points := mapAPIRoutePoints(p.Points)
	out := RoutePreview{
		Name:             p.Name,
		NameFromFile:     p.NameFromFile,
		Points:           points,
		Legs:             mapAPIRouteLegs(p.Legs),
		Departure:        points[0],
		Alternate:        mapAPIRouteAlternate(p.Alternate),
		EtdUtc:           p.ETDUTC,
		FileEtdUtc:       p.FileETDUTC,
		FileRegistration: p.FileRegistration,
		PerfOptions:      (*PerfOptions)(p.PerfOptions),
		Warnings:         mapAPIRouteWarnings(p.Warnings),
	}
	if p.LastPointRequired {
		out.LastPointRequired = true
		out.LastPointHint = (*RouteLastPoint)(p.LastPointHint)
	} else {
		out.Destination = &points[len(points)-1]
		out.Totals = new(mapAPIRouteTotals(p.Totals))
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
