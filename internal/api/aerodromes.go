package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// ListAerodromes lists aerodromes from the active reference seed with optional ICAO or name filtering.
// ctx: The request context.
// request: The list aerodromes parameters.
func (h Handler) ListAerodromes(
	ctx context.Context,
	request ListAerodromesRequestObject,
) (ListAerodromesResponseObject, error) {
	if _, ok := h.requireSession(ctx); !ok {
		return ListAerodromes401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	var query *string
	if request.Params.Q != nil {
		trimmed := strings.TrimSpace(*request.Params.Q)
		if trimmed != "" {
			query = &trimmed
		}
	}

	q := sqlc.New(h.pool)
	rows, err := q.ListCurrentSeedAerodromes(ctx, query)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list seed aerodromes", slog.Any(logging.KeyError, err))
		return ListAerodromesdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	refMeta, err := h.loadSeedReferenceMetadata(ctx, q)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load seed manifest", slog.Any(logging.KeyError, err))
		return ListAerodromesdefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	items := make([]AerodromeSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, AerodromeSummary{
			Icao:               r.Icao,
			Name:               r.Name,
			Country:            r.Country,
			AdCategory:         AerodromeCategory(r.AdCategory),
			Lat:                r.Lat,
			Lon:                r.Lon,
			ElevationFt:        int(r.ElevationFt),
			PrimaryFreqMhz:     r.PrimaryFreqMhz,
			PrimaryAtsCallsign: r.PrimaryAtsCallsign,
			OwnMetar:           r.OwnMetar,
			OwnTaf:             r.OwnTaf,
		})
	}
	return ListAerodromes200JSONResponse{Items: items, Reference: refMeta}, nil
}

// GetAerodrome returns an aerodrome's base data, runways, pinned weather stations and seed metadata.
// ctx: The request context.
// request: The aerodrome ICAO path parameter.
func (h Handler) GetAerodrome(
	ctx context.Context,
	request GetAerodromeRequestObject,
) (GetAerodromeResponseObject, error) {
	sess, ok := h.requireSession(ctx)
	if !ok {
		return GetAerodrome401JSONResponse{ErrorResponseJSONResponse: statusErrorResp(http.StatusUnauthorized)}, nil
	}

	icao := strings.ToUpper(strings.TrimSpace(request.Icao))
	q := sqlc.New(h.pool)
	ad, err := q.GetCurrentSeedAerodromeByICAO(ctx, icao)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GetAerodrome404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to fetch aerodrome", slog.Any(logging.KeyError, err))
		return GetAerodromedefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	runwayRows, err := q.ListRunwaysByAerodromeID(ctx, ad.ID)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list runways", slog.Any(logging.KeyError, err))
		return GetAerodromedefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	stationRows, err := q.ListPinnedStationsForAerodrome(ctx, sqlc.ListPinnedStationsForAerodromeParams{
		UserID:        sess.UserID,
		AerodromeIcao: ad.Icao,
	})
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list pinned stations", slog.Any(logging.KeyError, err))
		return GetAerodromedefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	refMeta, err := h.loadSeedReferenceMetadata(ctx, q)
	if err != nil {
		h.log().ErrorContext(ctx, "failed to load seed manifest", slog.Any(logging.KeyError, err))
		return GetAerodromedefaultJSONResponse{
			Body:       statusError(http.StatusInternalServerError),
			StatusCode: http.StatusInternalServerError,
		}, nil
	}

	return GetAerodrome200JSONResponse{
		Icao:               ad.Icao,
		Name:               ad.Name,
		Country:            ad.Country,
		AdCategory:         AerodromeCategory(ad.AdCategory),
		Lat:                ad.Lat,
		Lon:                ad.Lon,
		ElevationFt:        int(ad.ElevationFt),
		MagVarDeg:          ad.MagVarDeg,
		MagVarYear:         toIntPtr(ad.MagVarYear),
		PrimaryFreqMhz:     ad.PrimaryFreqMhz,
		PrimaryAtsCallsign: ad.PrimaryAtsCallsign,
		AtsRemarks:         ad.AtsRemarks,
		FuelGrades:         parseFuelGrades(ad.FuelGrades),
		ChartRef:           ad.ChartRef,
		OwnMetar:           ad.OwnMetar,
		OwnTaf:             ad.OwnTaf,
		Runways:            mapRunways(runwayRows),
		Stations:           mapAerodromeStations(stationRows),
		Reference:          refMeta,
	}, nil
}

func (h Handler) loadSeedReferenceMetadata(ctx context.Context, q *sqlc.Queries) (ReferenceMetadata, error) {
	manifest, err := q.GetSourceManifestWithVersion(ctx, seedSourceName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReferenceMetadata{
				Source:            seedSourceName,
				Expired:           true,
				DefaultSeedStatus: DefaultSeedStatusMissing,
			}, nil
		}
		return ReferenceMetadata{}, fmt.Errorf("failed to load seed reference metadata: %w", err)
	}
	return mapReferenceMetadata(manifest, h.nowUTC()), nil
}

func parseFuelGrades(raw []byte) *[]string {
	if len(raw) == 0 {
		return nil
	}
	var parsed []string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	return &parsed
}

func mapRunways(rows []sqlc.ReferenceRunway) []Runway {
	runways := make([]Runway, 0, len(rows))
	for _, r := range rows {
		runways = append(runways, mapRunway(r))
	}
	return runways
}

func mapAerodromeStations(rows []sqlc.ListPinnedStationsForAerodromeRow) []AerodromeStation {
	stations := make([]AerodromeStation, 0, len(rows))
	for _, s := range rows {
		reports := s.Reports
		if reports == nil {
			reports = []string{}
		}
		stations = append(stations, AerodromeStation{
			Icao:         s.StationIcao,
			Name:         s.Name,
			Country:      s.Country,
			Role:         StationPinRole(s.Role),
			Lat:          s.Lat,
			Lon:          s.Lon,
			ElevationFt:  int(s.ElevationFt),
			Reports:      reports,
			TafValidityH: toIntPtr(s.TafValidityH),
			Note:         s.Note,
		})
	}
	return stations
}

func mapRunway(r sqlc.ReferenceRunway) Runway {
	eligible := r.Status == string(Open) && r.Usage == string(Normal)
	headingBand := 0
	var headingSource *HeadingSource
	if r.HeadingSource != nil {
		hs := HeadingSource(*r.HeadingSource)
		headingSource = &hs
		if hs == Estimated {
			headingBand = estimatedHeadingBandDeg
		}
	}

	var declared *DeclaredDistances
	if r.HasDeclaredDistances && len(r.DeclaredDistancesM) > 0 {
		var d DeclaredDistances
		if err := json.Unmarshal(r.DeclaredDistancesM, &d); err == nil {
			declared = &d
		}
	}

	return Runway{
		Designator:           r.Designator,
		Status:               RunwayStatus(r.Status),
		Usage:                RunwayUsage(r.Usage),
		EligibleForPowered:   eligible,
		TrueHeading:          r.TrueHeading,
		HeadingSource:        headingSource,
		HeadingBandDeg:       headingBand,
		LengthM:              toIntPtr(r.LengthM),
		WidthM:               toIntPtr(r.WidthM),
		Surface:              r.Surface,
		DisplacedThresholdM:  toIntPtr(r.DisplacedThresholdM),
		ThresholdElevationFt: toIntPtr(r.ThresholdElevationFt),
		HasDeclaredDistances: r.HasDeclaredDistances,
		DeclaredDistancesM:   declared,
		Remarks:              r.Remarks,
	}
}
