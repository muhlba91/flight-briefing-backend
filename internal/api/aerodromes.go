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

	"github.com/muhlba91/flight-briefing-backend/internal/db"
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

	var rows []sqlc.ListCurrentSeedAerodromesRow
	var refMeta ReferenceMetadata
	err := db.WithReadTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		var readErr error
		if rows, readErr = q.ListCurrentSeedAerodromes(txCtx, query); readErr != nil {
			return fmt.Errorf("failed to list seed aerodromes: %w", readErr)
		}
		refMeta, readErr = h.loadSeedReferenceMetadata(txCtx, q)
		return readErr
	})
	if err != nil {
		h.log().ErrorContext(ctx, "failed to list aerodromes", slog.Any(logging.KeyError, err))
		return ListAerodromesdefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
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
	var ad sqlc.GetCurrentSeedAerodromeByICAORow
	var runwayRows []sqlc.ReferenceRunway
	var stationRows []sqlc.ListPinnedStationsForAerodromeRow
	var refMeta ReferenceMetadata
	err := db.WithReadTx(ctx, h.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		var readErr error
		ad, readErr = q.GetCurrentSeedAerodromeByICAO(txCtx, icao)
		if errors.Is(readErr, pgx.ErrNoRows) {
			return errNotFound
		}
		if readErr != nil {
			return fmt.Errorf("failed to fetch aerodrome: %w", readErr)
		}
		if runwayRows, readErr = q.ListRunwaysByAerodromeID(txCtx, ad.ID); readErr != nil {
			return fmt.Errorf("failed to list runways: %w", readErr)
		}
		stationRows, readErr = q.ListPinnedStationsForAerodrome(txCtx, sqlc.ListPinnedStationsForAerodromeParams{
			UserID:        sess.UserID,
			AerodromeIcao: ad.Icao,
		})
		if readErr != nil {
			return fmt.Errorf("failed to list pinned stations: %w", readErr)
		}
		refMeta, readErr = h.loadSeedReferenceMetadata(txCtx, q)
		return readErr
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			return GetAerodrome404JSONResponse(statusError(http.StatusNotFound)), nil
		}
		h.log().ErrorContext(ctx, "failed to load aerodrome", slog.Any(logging.KeyError, err))
		return GetAerodromedefaultJSONResponse{
			Body:       statusError(failureStatus(err)),
			StatusCode: failureStatus(err),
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
		MagVarYear:         db.ToIntPtr(ad.MagVarYear),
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
			TafValidityH: db.ToIntPtr(s.TafValidityH),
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
		LengthM:              db.ToIntPtr(r.LengthM),
		WidthM:               db.ToIntPtr(r.WidthM),
		Surface:              r.Surface,
		DisplacedThresholdM:  db.ToIntPtr(r.DisplacedThresholdM),
		ThresholdElevationFt: db.ToIntPtr(r.ThresholdElevationFt),
		HasDeclaredDistances: r.HasDeclaredDistances,
		DeclaredDistancesM:   declared,
		Remarks:              r.Remarks,
	}
}
