package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/profiles"
)

const (
	// Ok preserves the short alias for HealthStatusOk used by existing health endpoints.
	Ok = HealthStatusOk

	seedSourceName          = "seed"
	estimatedHeadingBandDeg = 7
	maxSettingsTextLength   = 128
	maxETDWindowMinutes     = 1440
	pgCodeUniqueViolation   = "23505"
)

var (
	errStaleRevision          = errors.New("stale base revision number")
	errRevisionNotConfirmable = errors.New("revision is not confirmable")
	errNotFound               = errors.New("resource not found")
	errTypeNotFound           = errors.New("aircraft type of the request not found")
)

type aircraftTypeDeleteConflictError struct {
	registrations []string
}

func (e *aircraftTypeDeleteConflictError) Error() string {
	return "aircraft type still has undeleted registrations"
}

// Handler implements the operations of the API contract.
type Handler struct {
	pool     *pgxpool.Pool
	logger   *slog.Logger
	now      func() time.Time
	briefing *briefing.Service
	jobs     *briefing.JobWorker
}

// NewHandler creates an API handler backed by pool and logger.
// pool: The PostgreSQL connection pool for serving queries.
// logger: The structured logger for error and audit details.
func NewHandler(pool *pgxpool.Pool, logger *slog.Logger) Handler {
	return Handler{
		pool:   pool,
		logger: logger,
		now:    time.Now,
	}
}

// WithClock returns a shallow copy of Handler using nowFn as its clock.
// nowFn: The clock function used for seed validity and weighing-date checks.
func (h Handler) WithClock(nowFn func() time.Time) Handler {
	h.now = nowFn
	return h
}

// WithBriefingService returns a shallow copy of Handler wired to the briefing orchestration service.
// svc: The briefing service handling quick-check defaults, flights, and snapshots.
func (h Handler) WithBriefingService(svc *briefing.Service) Handler {
	h.briefing = svc
	return h
}

// WithJobWorker returns a shallow copy of Handler which changes flights and queues and cancels briefing jobs with jobs.
// jobs: The worker which creates, changes, refreshes and cancels.
func (h Handler) WithJobWorker(jobs *briefing.JobWorker) Handler {
	h.jobs = jobs
	return h
}

// GetHealth reports that the API answers.
// ctx: The request context.
// request: The request without parameters.
func (Handler) GetHealth(_ context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	return GetHealth200JSONResponse{Status: Ok}, nil
}

// AuthLogin returns 503 when invoked directly without the transport OIDC wrapper.
// ctx: The request context.
// request: The auth login request.
func (Handler) AuthLogin(_ context.Context, _ AuthLoginRequestObject) (AuthLoginResponseObject, error) {
	return AuthLogindefaultJSONResponse{
		Body:       statusError(http.StatusServiceUnavailable),
		StatusCode: http.StatusServiceUnavailable,
	}, nil
}

// AuthCallback returns 503 when invoked directly without the transport OIDC wrapper.
// ctx: The request context.
// request: The auth callback request.
func (Handler) AuthCallback(_ context.Context, _ AuthCallbackRequestObject) (AuthCallbackResponseObject, error) {
	return AuthCallbackdefaultJSONResponse{
		Body:       statusError(http.StatusServiceUnavailable),
		StatusCode: http.StatusServiceUnavailable,
	}, nil
}

// AuthLogout returns 503 when invoked directly without the transport OIDC wrapper.
// ctx: The request context.
// request: The auth logout request.
func (Handler) AuthLogout(_ context.Context, _ AuthLogoutRequestObject) (AuthLogoutResponseObject, error) {
	return AuthLogoutdefaultJSONResponse{
		Body:       statusError(http.StatusServiceUnavailable),
		StatusCode: http.StatusServiceUnavailable,
	}, nil
}

// SeedStatus loads the seed source manifest from PostgreSQL and computes its health and expiry status.
// ctx: The request context.
// pool: The PostgreSQL connection pool; when nil, returns a missing status without error.
// nowUTC: The reference timestamp used to evaluate valid_from and valid_to boundaries in UTC.
func SeedStatus(ctx context.Context, pool *pgxpool.Pool, nowUTC time.Time) (SystemStatusResponse, error) {
	missing := SystemStatusResponse{
		Seed: SourceStatus{
			Source:  seedSourceName,
			Enabled: false,
			Mode:    Manual,
			Status:  SourceHealthStatusMissing,
			Expired: true,
		},
	}
	if pool == nil {
		return missing, nil
	}

	row, err := sqlc.New(pool).GetSourceManifestWithVersion(ctx, seedSourceName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return missing, nil
		}
		return SystemStatusResponse{}, fmt.Errorf("failed to load seed manifest: %w", err)
	}
	return SystemStatusResponse{Seed: mapSourceStatus(row, nowUTC)}, nil
}

// EvaluateSeedStatus computes the four-state reference seed status for the given manifest row and timestamp.
// enabled: Whether the seed source is enabled.
// manifestStatus: The stored manifest health status string.
// validFrom: Optional AIRAC validity start date.
// validTo: Optional AIRAC validity end date.
// now: The reference timestamp, normalized to UTC before comparing dates.
func EvaluateSeedStatus(
	enabled bool,
	manifestStatus string,
	validFrom *time.Time,
	validTo *time.Time,
	now time.Time,
) DefaultSeedStatus {
	if !enabled || manifestStatus != string(SourceHealthStatusOk) || validFrom == nil || validTo == nil {
		return DefaultSeedStatusMissing
	}
	utc := now.UTC()
	today := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	vf := validFrom.UTC()
	vt := validTo.UTC()
	start := time.Date(vf.Year(), vf.Month(), vf.Day(), 0, 0, 0, 0, time.UTC)
	end := time.Date(vt.Year(), vt.Month(), vt.Day(), 0, 0, 0, 0, time.UTC)
	if today.Before(start) {
		return DefaultSeedStatusNotYetEffective
	}
	if today.After(end) {
		return DefaultSeedStatusExpired
	}
	return DefaultSeedStatusOk
}

func (h Handler) log() *slog.Logger {
	if h.logger != nil {
		return h.logger
	}
	return logging.New(io.Discard)
}

func (h Handler) nowUTC() time.Time {
	if h.now != nil {
		return h.now().UTC()
	}
	return time.Now().UTC()
}

func (h Handler) requireSession(ctx context.Context) (auth.Session, bool) {
	return auth.SessionFromContext(ctx)
}

func statusError(code int) Error {
	return Error{Message: http.StatusText(code)}
}

func codedError(status int, code ErrorCode) Error {
	return Error{Message: http.StatusText(status), Code: &code}
}

func statusErrorResp(code int) ErrorResponseJSONResponse {
	return ErrorResponseJSONResponse{Message: http.StatusText(code)}
}

func validationError(msgs []profiles.Message) ValidationErrorResponseJSONResponse {
	return ValidationErrorResponseJSONResponse{
		Message:  http.StatusText(http.StatusUnprocessableEntity),
		Messages: toPlausibilityMessages(msgs),
	}
}

func toPlausibilityMessages(msgs []profiles.Message) []PlausibilityMessage {
	out := make([]PlausibilityMessage, 0, len(msgs))
	for _, m := range msgs {
		sev := MessageSeverityError
		if m.Severity == profiles.SeverityWarning {
			sev = MessageSeverityWarning
		}
		out = append(out, PlausibilityMessage{
			Severity: sev,
			Code:     m.Code,
			Field:    m.Field,
			Message:  m.Message,
		})
	}
	return out
}

func toDiffItems(items []profiles.DiffItem) []RevisionDiffItem {
	out := make([]RevisionDiffItem, 0, len(items))
	for _, item := range items {
		out = append(out, RevisionDiffItem{
			Path:     item.Path,
			OldValue: item.OldValue,
			NewValue: item.NewValue,
		})
	}
	return out
}

func toDatePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	d := openapi_types.Date{Time: time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)}
	return &d
}

func toIntPtr(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func toInt32Ptr(v *int) *int32 {
	if v == nil {
		return nil
	}
	//nolint:gosec // minute offsets are validated within 0 to 1440
	n := int32(*v)
	return &n
}

// failureStatus is the status of a request whose database call failed without an answer of its own. A transaction
// which ran into its limit is 503 without a code, as the result of its commit can be unknown.
func failureStatus(err error) int {
	if db.IsTxLimit(err) {
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// conflictError returns the 409 body of a save which another save or another entry of the user prevented.
func conflictError(err error) (Error, bool) {
	if errors.Is(err, errStaleRevision) {
		return codedError(http.StatusConflict, ErrorCodeStaleRevision), true
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgCodeUniqueViolation {
		return Error{}, false
	}
	switch pgErr.ConstraintName {
	case "uq_aircraft_type_user_code_active":
		return codedError(http.StatusConflict, ErrorCodeDuplicateAircraftTypeCode), true
	case "uq_registration_user_reg_active":
		return codedError(http.StatusConflict, ErrorCodeDuplicateRegistration), true
	default:
		// the other unique keys of a save number revisions, so a concurrent save took the number
		return codedError(http.StatusConflict, ErrorCodeStaleRevision), true
	}
}

func seedStatusFromRow(row sqlc.GetSourceManifestWithVersionRow, now time.Time) DefaultSeedStatus {
	return EvaluateSeedStatus(row.Enabled, row.Status, row.ValidFrom, row.ValidTo, now)
}

func isSeedExpired(row sqlc.GetSourceManifestWithVersionRow, now time.Time) bool {
	return seedStatusFromRow(row, now) != DefaultSeedStatusOk
}

func mapSourceStatus(row sqlc.GetSourceManifestWithVersionRow, now time.Time) SourceStatus {
	expired := isSeedExpired(row, now)
	status := SourceHealthStatus(row.Status)
	if !row.Enabled {
		status = SourceHealthStatusMissing
	} else if status == SourceHealthStatusOk && expired {
		status = SourceHealthStatusStale
	}
	hash := row.VersionHash
	if hash == nil {
		hash = row.Sha256
	}
	return SourceStatus{
		Source:    row.Source,
		Enabled:   row.Enabled,
		Mode:      SourceMode(row.Mode),
		Status:    status,
		Edition:   row.Edition,
		ValidFrom: toDatePtr(row.ValidFrom),
		ValidTo:   toDatePtr(row.ValidTo),
		Expired:   expired,
		Hash:      hash,
		LastOkAt:  row.LastOkAt,
	}
}

func mapReferenceMetadata(row sqlc.GetSourceManifestWithVersionRow, now time.Time) ReferenceMetadata {
	edition := ""
	if row.Edition != nil {
		edition = *row.Edition
	}
	seedSt := seedStatusFromRow(row, now)
	return ReferenceMetadata{
		Source:            row.Source,
		Edition:           edition,
		ValidFrom:         toDatePtr(row.ValidFrom),
		ValidTo:           toDatePtr(row.ValidTo),
		Expired:           seedSt != DefaultSeedStatusOk,
		DefaultSeedStatus: seedSt,
	}
}

func uuidPtrToOpenAPI(id *uuid.UUID) *openapi_types.UUID {
	if id == nil {
		return nil
	}
	val := *id
	return &val
}

func loadSettingsOrEnsure(ctx context.Context, q *sqlc.Queries, userID uuid.UUID) (sqlc.AppSetting, error) {
	row, err := q.GetSettings(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = q.EnsureSettings(ctx, userID)
	}
	if err != nil {
		return sqlc.AppSetting{}, fmt.Errorf("failed to load settings: %w", err)
	}
	return row, nil
}
