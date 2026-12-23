package briefing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// Service orchestrates weather retrieval, deterministic minima evaluation, and flight/snapshot persistence.
type Service struct {
	pool           *pgxpool.Pool
	rules          *rules.Rules
	weather        WeatherFetcher
	weatherMetrics *weather.Metrics
	appVersion     string
	logger         *slog.Logger
	now            func() time.Time
	fetchDeadline  time.Duration
}

// NewService creates a briefing orchestration service.
// pool: PostgreSQL connection pool for flight and snapshot persistence.
// loadedRules: Validated embedded limits rules configuration.
// fetcher: Weather client used to fetch single-station METAR and TAF reports concurrently.
// weatherMetrics: Optional Prometheus metrics collector for recording unrecognized weather tokens.
// appVersion: Running application version recorded on created briefing snapshots.
// logger: Structured logger for warnings and operational errors.
func NewService(
	pool *pgxpool.Pool,
	loadedRules *rules.Rules,
	fetcher WeatherFetcher,
	weatherMetrics *weather.Metrics,
	appVersion string,
	logger *slog.Logger,
) *Service {
	if logger == nil {
		logger = logging.New(io.Discard)
	}
	if strings.TrimSpace(appVersion) == "" {
		appVersion = "local"
	}
	return &Service{
		pool:           pool,
		rules:          loadedRules,
		weather:        fetcher,
		weatherMetrics: weatherMetrics,
		appVersion:     appVersion,
		logger:         logger,
		now:            time.Now,
		fetchDeadline:  DefaultFetchDeadline,
	}
}

// WithClock returns a shallow copy of Service using clockFn as its UTC clock.
// clockFn: Clock function returning the current time.
func (s *Service) WithClock(clockFn func() time.Time) *Service {
	cp := *s
	if clockFn != nil {
		cp.now = clockFn
	}
	return &cp
}

// WithFetchDeadline returns a shallow copy of Service using deadline as the total weather fetch deadline.
// deadline: Maximum duration spent fetching weather reports before continuing with missing sources.
func (s *Service) WithFetchDeadline(deadline time.Duration) *Service {
	cp := *s
	if deadline > 0 {
		cp.fetchDeadline = deadline
	}
	return &cp
}

// GetQuickCheckDefaults returns pre-filled ETD, window, recent aerodromes, and preferred aircraft defaults.
// ctx: Request context.
// userID: Authenticated user UUID.
func (s *Service) GetQuickCheckDefaults(ctx context.Context, userID uuid.UUID) (QuickCheckDefaults, error) {
	if s.pool == nil {
		return QuickCheckDefaults{}, ErrNilPool
	}
	if s.rules == nil {
		return QuickCheckDefaults{}, ErrNilRules
	}

	q := sqlc.New(s.pool)
	settingsRow, err := loadSettingsOrEnsure(ctx, q, userID)
	if err != nil {
		return QuickCheckDefaults{}, err
	}

	recent, err := q.ListRecentFlightAerodromes(ctx, userID)
	if err != nil {
		return QuickCheckDefaults{}, fmt.Errorf("failed to list recent aerodromes: %w", err)
	}

	homeBaseStr, hasHomeBase, err := loadPilotHomeBase(ctx, q, userID)
	if err != nil {
		return QuickCheckDefaults{}, err
	}
	var homeBase *string
	if hasHomeBase {
		homeBase = &homeBaseStr
	}
	if len(recent) == 0 && homeBase != nil {
		recent = []string{*homeBase}
	}

	regs, err := q.ListRegistrations(ctx, userID)
	if err != nil {
		return QuickCheckDefaults{}, fmt.Errorf("failed to list registrations: %w", err)
	}
	lastUsed, err := q.GetLastUsedActiveRegistration(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return QuickCheckDefaults{}, fmt.Errorf("failed to load last used registration: %w", err)
	}

	resolvedID, resSource, prefInactive := resolvePreferredAircraft(
		settingsRow.PreferredRegistrationID,
		regs,
		lastUsed,
	)

	beforeMin := s.rules.Defaults.ETDBeforeMin
	if settingsRow.EtdBeforeMinDefault != nil {
		beforeMin = int(*settingsRow.EtdBeforeMinDefault)
	}
	afterMin := s.rules.Defaults.ETDAfterMin
	if settingsRow.EtdAfterMinDefault != nil {
		afterMin = int(*settingsRow.EtdAfterMinDefault)
	}

	return QuickCheckDefaults{
		ETDUTC:                  resolveDefaultETD(s.nowUTC(), settingsRow.EtdDefaultRule),
		ETDBeforeMin:            beforeMin,
		ETDAfterMin:             afterMin,
		RecentAerodromes:        recent,
		HomeBase:                homeBase,
		ResolvedRegistrationID:  resolvedID,
		ResolutionSource:        resSource,
		PreferredRegistrationID: settingsRow.PreferredRegistrationID,
		PreferredInactive:       prefInactive,
	}, nil
}

// CreateQuickCheck creates a single-aerodrome quick-check flight and its initial briefing snapshot.
// ctx: Request context.
// userID: Authenticated user UUID.
// params: Validated quick-check flight parameters.
func (s *Service) CreateQuickCheck(
	ctx context.Context,
	userID uuid.UUID,
	params CreateQuickCheckParams,
) (FlightDetail, error) {
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	if s.rules == nil {
		return FlightDetail{}, ErrNilRules
	}

	norm, err := validateCreateQuickCheckParams(params)
	if err != nil {
		return FlightDetail{}, err
	}

	evalOut, err := s.evaluateQuickCheckSnapshot(
		ctx,
		userID,
		norm.TargetAerodrome,
		norm.ETDUTC,
		norm.ETDBeforeMin,
		norm.ETDAfterMin,
		norm.RegistrationID,
		false,
		false,
		true,
	)
	if err != nil {
		return FlightDetail{}, err
	}

	createdFlight, createdSnap, err := s.createQuickCheckFlightTx(
		ctx,
		userID,
		norm,
		evalOut.flightParams,
		evalOut.evalRes,
		evalOut.seedState,
	)
	if err != nil {
		return FlightDetail{}, err
	}

	snapDetail := assembleSnapshotDetail(createdSnap, evalOut.flightParams, evalOut.evalRes)
	return FlightDetail{
		Flight:          mapFlightSummary(createdFlight, evalOut.regLabel, &snapDetail),
		LatestSnapshot:  &snapDetail,
		ChangeSinceMark: []SnapshotChangeItem{},
	}, nil
}

// GetFlight returns a flight, its latest snapshot, and any change-since-mark diff.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (s *Service) GetFlight(ctx context.Context, userID, flightID uuid.UUID) (FlightDetail, error) {
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	return s.loadFlightDetailTx(ctx, userID, flightID)
}

// ListFlights lists the authenticated user's flights with their latest snapshot summary.
// ctx: Request context.
// userID: Authenticated user UUID.
// limit: Optional maximum number of rows (defaults to 50, capped at 200).
func (s *Service) ListFlights(ctx context.Context, userID uuid.UUID, limit *int) ([]FlightSummary, error) {
	if s.pool == nil {
		return nil, ErrNilPool
	}
	effLimit := defaultFlightsListLimit
	if limit != nil && *limit > 0 {
		effLimit = min(*limit, maxFlightsListLimit)
	}

	q := sqlc.New(s.pool)
	rows, err := q.ListFlightsByUser(ctx, sqlc.ListFlightsByUserParams{
		UserID: userID,
		Limit:  int32(effLimit),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list flights: %w", err)
	}

	regCache := make(map[uuid.UUID]string)
	items := make([]FlightSummary, 0, len(rows))
	for _, r := range rows {
		regLabel := resolveCachedRegistrationLabel(ctx, q, userID, r.RegistrationID, regCache)
		items = append(items, mapListedFlightSummary(r, regLabel))
	}
	return items, nil
}

// RefreshFlight re-fetches weather (bypassing cache subject to AWC cooldown) and appends a refresh snapshot.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (s *Service) RefreshFlight(ctx context.Context, userID, flightID uuid.UUID) (FlightDetail, error) {
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	if s.rules == nil {
		return FlightDetail{}, ErrNilRules
	}

	q := sqlc.New(s.pool)
	flight, err := q.GetFlightByID(ctx, sqlc.GetFlightByIDParams{ID: flightID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return FlightDetail{}, ErrFlightNotFound
		}
		return FlightDetail{}, fmt.Errorf("failed to load flight: %w", err)
	}
	if flight.TargetAerodrome == nil {
		return FlightDetail{}, ErrAerodromeNotFound
	}

	evalOut, err := s.evaluateQuickCheckSnapshot(
		ctx,
		userID,
		*flight.TargetAerodrome,
		flight.EtdUtc,
		toIntPtr(flight.EtdBeforeMin),
		toIntPtr(flight.EtdAfterMin),
		flight.RegistrationID,
		true,
		true,
		false,
	)
	if err != nil {
		return FlightDetail{}, err
	}

	var detail FlightDetail
	err = db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		tq := sqlc.New(tx)
		locked, lockErr := lockFlightForUpdate(txCtx, tq, userID, flightID)
		if lockErr != nil {
			return lockErr
		}
		if !flightBriefingInputsEqual(locked, flight) {
			return fmt.Errorf("%w: flight parameters changed concurrently", ErrConflict)
		}
		if _, _, appErr := appendNextSnapshotTx(
			txCtx,
			tq,
			userID,
			flightID,
			TriggerRefresh,
			s.appVersion,
			evalOut.flightParams,
			evalOut.evalRes,
			evalOut.seedState,
		); appErr != nil {
			return appErr
		}
		var loadErr error
		detail, loadErr = loadFlightDetailInTx(txCtx, tq, userID, locked)
		return loadErr
	})
	if err != nil {
		return FlightDetail{}, err
	}

	return detail, nil
}

// MarkFlightBriefed marks a flight as briefed against snapshotID (or the latest snapshot when nil).
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
// snapshotID: Optional snapshot UUID belonging to flightID; defaults to latest snapshot.
func (s *Service) MarkFlightBriefed(
	ctx context.Context,
	userID, flightID uuid.UUID,
	snapshotID *uuid.UUID,
) (FlightDetail, error) {
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}

	now := s.nowUTC()
	var detail FlightDetail
	err := db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, lockErr := lockFlightForUpdate(txCtx, q, userID, flightID); lockErr != nil {
			return lockErr
		}
		targetSnapID, snapErr := resolveMarkTargetSnapshotID(txCtx, q, userID, flightID, snapshotID)
		if snapErr != nil {
			return snapErr
		}

		updated, markErr := q.MarkFlightBriefed(txCtx, sqlc.MarkFlightBriefedParams{
			ID:                flightID,
			UserID:            userID,
			BriefedSnapshotID: targetSnapID,
			BriefedAt:         now,
		})
		if markErr != nil {
			return fmt.Errorf("failed to mark flight briefed: %w", markErr)
		}
		var loadErr error
		detail, loadErr = loadFlightDetailInTx(txCtx, q, userID, updated)
		return loadErr
	})
	if err != nil {
		return FlightDetail{}, err
	}

	return detail, nil
}

// UnmarkFlightBriefed clears briefed_snapshot_id and briefed_at on a flight.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (s *Service) UnmarkFlightBriefed(ctx context.Context, userID, flightID uuid.UUID) (FlightDetail, error) {
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}

	var detail FlightDetail
	err := db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, lockErr := q.GetFlightByIDForUpdate(txCtx, sqlc.GetFlightByIDForUpdateParams{
			ID:     flightID,
			UserID: userID,
		}); lockErr != nil {
			if errors.Is(lockErr, pgx.ErrNoRows) {
				return ErrFlightNotFound
			}
			return fmt.Errorf("failed to lock flight for unmark: %w", lockErr)
		}
		updated, unmarkErr := q.UnmarkFlightBriefed(txCtx, sqlc.UnmarkFlightBriefedParams{
			ID:     flightID,
			UserID: userID,
		})
		if unmarkErr != nil {
			return fmt.Errorf("failed to unmark flight: %w", unmarkErr)
		}
		var loadErr error
		detail, loadErr = loadFlightDetailInTx(txCtx, q, userID, updated)
		return loadErr
	})
	if err != nil {
		return FlightDetail{}, err
	}

	return detail, nil
}

// DeleteFlight deletes a flight and all of its immutable snapshots inside a single guarded transaction.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (s *Service) DeleteFlight(ctx context.Context, userID, flightID uuid.UUID) error {
	if s.pool == nil {
		return ErrNilPool
	}

	return db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.GetFlightByIDForUpdate(txCtx, sqlc.GetFlightByIDForUpdateParams{
			ID:     flightID,
			UserID: userID,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrFlightNotFound
			}
			return fmt.Errorf("failed to lock flight for delete: %w", err)
		}

		// the cascade has no guaranteed order, and the job must be locked before the sequence
		if err := q.DeleteBriefingJobsByFlightID(txCtx, sqlc.DeleteBriefingJobsByFlightIDParams{
			FlightID: flightID,
			UserID:   userID,
		}); err != nil {
			return fmt.Errorf("failed to delete flight briefing jobs: %w", err)
		}
		if err := q.SetDeleteReason(txCtx, deleteReasonFlight); err != nil {
			return fmt.Errorf("failed to set snapshot delete reason: %w", err)
		}
		if _, err := q.UnmarkFlightBriefed(txCtx, sqlc.UnmarkFlightBriefedParams{
			ID:     flightID,
			UserID: userID,
		}); err != nil {
			return fmt.Errorf("failed to clear flight briefed mark: %w", err)
		}
		if _, err := q.DeleteSnapshotsByFlightID(txCtx, sqlc.DeleteSnapshotsByFlightIDParams{
			FlightID: flightID,
			UserID:   userID,
		}); err != nil {
			return fmt.Errorf("failed to delete flight snapshots: %w", err)
		}
		if _, err := q.DeleteFlightByID(txCtx, sqlc.DeleteFlightByIDParams{
			ID:     flightID,
			UserID: userID,
		}); err != nil {
			return fmt.Errorf("failed to delete flight: %w", err)
		}
		return nil
	})
}

func (s *Service) nowUTC() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) effectiveFetchDeadline() time.Duration {
	if s.fetchDeadline > 0 {
		return s.fetchDeadline
	}
	return DefaultFetchDeadline
}
