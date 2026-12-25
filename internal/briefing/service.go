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
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

// Service holds the inputs of the briefing evaluation and reads and changes stored flights.
type Service struct {
	pool           *pgxpool.Pool
	rules          *rules.Rules
	weather        WeatherFetcher
	weatherMetrics *weather.Metrics
	appVersion     string
	logger         *slog.Logger
	now            func() time.Time
	fetchDeadline  time.Duration
	maxStations    int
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
		maxStations:    DefaultMaxStations,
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

// WithMaxStations returns a shallow copy of Service which uses at most limit weather stations per briefing.
// limit: Number of stations, each counted once; a value of 0 or less keeps the current one.
func (s *Service) WithMaxStations(limit int) *Service {
	cp := *s
	if limit > 0 {
		cp.maxStations = limit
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

// ListFlights lists the authenticated user's flights with their latest snapshot summary and newest job. The
// second result is true when there are more flights than the limit.
// ctx: Request context.
// userID: Authenticated user UUID.
// limit: Optional maximum number of rows, 1 to 200, default 50.
func (s *Service) ListFlights(ctx context.Context, userID uuid.UUID, limit *int) ([]FlightSummary, bool, error) {
	if s.pool == nil {
		return nil, false, ErrNilPool
	}
	effLimit, err := listLimit(limit, defaultFlightsListLimit, maxFlightsListLimit)
	if err != nil {
		return nil, false, err
	}

	q := sqlc.New(s.pool)
	// one more row than asked for tells whether there are older ones
	rows, err := q.ListFlightsByUser(ctx, sqlc.ListFlightsByUserParams{
		UserID: userID,
		Limit:  int32(effLimit) + 1, //nolint:gosec // listLimit bounds it
	})
	if err != nil {
		return nil, false, fmt.Errorf("failed to list flights: %w", err)
	}
	more := len(rows) > effLimit
	if more {
		rows = rows[:effLimit]
	}

	regCache := make(map[uuid.UUID]string)
	items := make([]FlightSummary, 0, len(rows))
	for _, r := range rows {
		regLabel, labelErr := resolveCachedRegistrationLabel(ctx, q, userID, r.RegistrationID, regCache)
		if labelErr != nil {
			return nil, false, labelErr
		}
		items = append(items, mapListedFlightSummary(r, optionalText(regLabel)))
	}
	return items, more, nil
}

// listLimit returns the number of entries of a list, the default without a limit.
func listLimit(limit *int, fallback, highest int) (int, error) {
	if limit == nil {
		return fallback, nil
	}
	if *limit < 1 || *limit > highest {
		field := "limit"
		return 0, &ValidationError{Messages: []profiles.Message{{
			Severity: profiles.SeverityError,
			Code:     "invalid_limit",
			Field:    &field,
			Message:  fmt.Sprintf("limit must be between 1 and %d", highest),
		}}}
	}
	return *limit, nil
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
		latest, latestErr := q.GetLatestSnapshotByFlightID(txCtx, sqlc.GetLatestSnapshotByFlightIDParams{
			FlightID: flightID,
			UserID:   userID,
		})
		if latestErr != nil {
			if errors.Is(latestErr, pgx.ErrNoRows) {
				return ErrNoSnapshot
			}
			return fmt.Errorf("failed to load latest snapshot for mark: %w", latestErr)
		}
		targetSnapID := latest.ID
		if snapshotID != nil {
			if snapErr := verifyFlightSnapshot(txCtx, q, userID, flightID, *snapshotID); snapErr != nil {
				return snapErr
			}
			targetSnapID = *snapshotID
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

// UpdateFlight changes the title and the description of a flight, without a new snapshot or job.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
// params: New texts, at least one of them set.
func (s *Service) UpdateFlight(
	ctx context.Context,
	userID, flightID uuid.UUID,
	params UpdateFlightParams,
) (FlightDetail, error) {
	if s.pool == nil {
		return FlightDetail{}, ErrNilPool
	}
	if params.Title == nil && params.Description == nil {
		return FlightDetail{}, &ValidationError{Messages: []profiles.Message{{
			Severity: profiles.SeverityError,
			Code:     "required",
			Message:  "title or description is required",
		}}}
	}
	var title string
	var description *string
	var msgs, descriptionMsgs []profiles.Message
	if params.Title != nil {
		title, msgs = validateFlightTitle(*params.Title)
	}
	if params.Description != nil {
		description, descriptionMsgs = validateFlightDescription(*params.Description)
		msgs = append(msgs, descriptionMsgs...)
	}
	if len(msgs) > 0 {
		return FlightDetail{}, &ValidationError{Messages: msgs}
	}

	var detail FlightDetail
	err := db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		flight, err := lockFlightForUpdate(txCtx, q, userID, flightID)
		if err != nil {
			return err
		}
		texts := sqlc.UpdateFlightTextsParams{
			ID: flightID, UserID: userID, Title: flight.Title, Description: flight.Description,
		}
		if params.Title != nil {
			routeName, loadErr := automaticRouteName(txCtx, q, userID, title, flight.RouteID)
			if loadErr != nil {
				return loadErr
			}
			texts.Title = titleOrAutomatic(title, routeName, flight.TargetAerodrome)
		}
		if params.Description != nil {
			texts.Description = description
		}
		updated, err := q.UpdateFlightTexts(txCtx, texts)
		if err != nil {
			return fmt.Errorf("failed to update flight texts: %w", err)
		}
		detail, err = loadFlightDetailInTx(txCtx, q, userID, updated)
		return err
	})
	if err != nil {
		return FlightDetail{}, err
	}
	return detail, nil
}

// DeleteFlight deletes a flight, all of its immutable snapshots and of a route flight its route and files inside a
// single guarded transaction.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (s *Service) DeleteFlight(ctx context.Context, userID, flightID uuid.UUID) error {
	if s.pool == nil {
		return ErrNilPool
	}

	return db.WithTx(ctx, s.pool, func(txCtx context.Context, tx pgx.Tx) error {
		q := sqlc.New(tx)
		flight, err := q.GetFlightByIDForUpdate(txCtx, sqlc.GetFlightByIDForUpdateParams{
			ID:     flightID,
			UserID: userID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrFlightNotFound
			}
			return fmt.Errorf("failed to lock flight for delete: %w", err)
		}

		// the cascade has no guaranteed order, and the job must be locked before the sequence
		if deleteErr := q.DeleteBriefingJobsByFlightID(txCtx, sqlc.DeleteBriefingJobsByFlightIDParams{
			FlightID: flightID,
			UserID:   userID,
		}); deleteErr != nil {
			return fmt.Errorf("failed to delete flight briefing jobs: %w", deleteErr)
		}
		if reasonErr := q.SetDeleteReason(txCtx, deleteReasonFlight); reasonErr != nil {
			return fmt.Errorf("failed to set snapshot delete reason: %w", reasonErr)
		}
		if _, unmarkErr := q.UnmarkFlightBriefed(txCtx, sqlc.UnmarkFlightBriefedParams{
			ID:     flightID,
			UserID: userID,
		}); unmarkErr != nil {
			return fmt.Errorf("failed to clear flight briefed mark: %w", unmarkErr)
		}
		if _, deleteErr := q.DeleteSnapshotsByFlightID(txCtx, sqlc.DeleteSnapshotsByFlightIDParams{
			FlightID: flightID,
			UserID:   userID,
		}); deleteErr != nil {
			return fmt.Errorf("failed to delete flight snapshots: %w", deleteErr)
		}
		if _, deleteErr := q.DeleteFlightByID(txCtx, sqlc.DeleteFlightByIDParams{
			ID:     flightID,
			UserID: userID,
		}); deleteErr != nil {
			return fmt.Errorf("failed to delete flight: %w", deleteErr)
		}
		return deleteRouteTx(txCtx, q, userID, flight.RouteID)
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
