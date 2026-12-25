package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
	"github.com/muhlba91/flight-briefing-backend/internal/transport"
)

const pilotDocument = `{"kind": "pilot", "document": ` +
	`"format_version: 1\nkind: pilot\nhome_base: LZZ1\nnight_vfr_privilege: false\n"}`

// asOwner changes the database behind the back of the service, for instance to make one of its queries fail.
func asOwner(t *testing.T, sql string) {
	t.Helper()

	owner, err := db.OpenPool(context.Background(), os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	defer owner.Close()
	_, err = owner.Exec(context.Background(), sql)
	require.NoError(t, err)
}

func (e jobsEnv) flightBody(extra string) string {
	return `{"target_aerodrome": "LZZ1", "etd_utc": "` + e.etd.Format(time.RFC3339) + `"` + extra + `}`
}

func requireError(t *testing.T, w *httptest.ResponseRecorder, status int, code api.ErrorCode) {
	t.Helper()

	require.Equal(t, status, w.Code, w.Body.String())
	var body api.Error
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotNil(t, body.Code, w.Body.String())
	assert.Equal(t, code, *body.Code)
}

func TestErrors_SomethingNamedInTheRequestIsNotFound(t *testing.T) {
	e := newJobsEnv(t, nil)
	startJobs(t, e.worker)
	send := e.signIn(e.ctx, t, "named")
	flight := e.create(t)
	e.release <- struct{}{}
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	unknown := `"` + uuid.NewString() + `"`
	registration, err := json.Marshal(api.RegistrationUpsert{
		Registration: "ZZ-TS1", TypeId: uuid.New(), Active: true, Data: sampleRegistrationData(725),
	})
	require.NoError(t, err)
	aircraftID := e.routeAircraft(t, "TS20", "ZZ-TS2", true, false)
	update, err := json.Marshal(api.RegistrationUpdate{
		Registration: "ZZ-TS2", TypeId: uuid.New(), Active: true, Data: sampleRegistrationData(725), BaseRevNo: 1,
	})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		method, path, body string
		code               api.ErrorCode
	}{
		"type of a saved registration": {
			http.MethodPut, "/api/aircraft/registrations/" + aircraftID.String(), string(update),
			api.ErrorCodeAircraftTypeNotFound,
		},
		"aerodrome of a new flight": {
			http.MethodPost, "/api/flights", strings.Replace(e.flightBody(""), "LZZ1", "LZZ0", 1),
			api.ErrorCodeAerodromeNotFound,
		},
		"aircraft of a new flight": {
			http.MethodPost, "/api/flights", e.flightBody(`, "registration_id": ` + unknown),
			api.ErrorCodeRegistrationNotFound,
		},
		"preferred aircraft": {
			http.MethodPatch, "/api/settings", `{"preferred_registration_id": ` + unknown + `}`,
			api.ErrorCodeRegistrationNotFound,
		},
		"type of a new registration": {
			http.MethodPost, "/api/aircraft/registrations", string(registration), api.ErrorCodeAircraftTypeNotFound,
		},
		"briefing to mark": {
			http.MethodPost, "/api/flights/" + flight.Id.String() + "/mark", `{"snapshot_id": ` + unknown + `}`,
			api.ErrorCodeSnapshotNotFound,
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireError(t, send(tc.method, tc.path, tc.body), http.StatusNotFound, tc.code)
		})
	}

	for name, tc := range map[string]struct{ method, path, body string }{
		"flight":         {http.MethodGet, "/api/flights/%s", ""},
		"flight to mark": {http.MethodPost, "/api/flights/%s/mark", `{"snapshot_id": ` + unknown + `}`},
		"registration":   {http.MethodPut, "/api/aircraft/registrations/%s", string(update)},
	} {
		t.Run(name+" of the path has no code", func(t *testing.T) {
			w := send(tc.method, fmt.Sprintf(tc.path, uuid.NewString()), tc.body)
			assert.Equal(t, http.StatusNotFound, w.Code)
			assert.NotContains(t, w.Body.String(), `"code"`)
		})
	}
}

func TestErrors_WithoutReferenceData(t *testing.T) {
	e := newJobsEnv(t, func(cfg *briefing.JobConfig) { cfg.RefreshCooldown = 0 })
	startJobs(t, e.worker)
	send := e.signIn(e.ctx, t, "reference")
	flight := e.create(t)
	e.release <- struct{}{}
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, flight.Id).State)
	asOwner(t, `UPDATE reference.source_manifest SET current_version_id = NULL`)

	for _, w := range []*httptest.ResponseRecorder{
		send(http.MethodPost, "/api/flights", e.flightBody("")),
		send(http.MethodPost, "/api/flights/"+flight.Id.String()+"/refresh", ""),
	} {
		requireError(t, w, http.StatusServiceUnavailable, api.ErrorCodeReferenceDataMissing)
		assert.Empty(t, w.Header().Get("Retry-After"))
	}

	var flights, jobs int
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT count(*) FROM app.flight`).Scan(&flights))
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT count(*) FROM app.briefing_job`).Scan(&jobs))
	assert.Equal(t, 1, flights)
	assert.Equal(t, 1, jobs)
}

func TestErrors_RefusedSession(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "refused")

	r := httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/api/settings",
		strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Cookie", auth.SessionCookieName+"=refused")
	logger := logging.New(io.Discard)
	for _, tc := range []struct {
		code    api.ErrorCode
		allowed string
	}{
		{api.ErrorCodeCsrfRejected, "sub-jobs-a"},
		{api.ErrorCodeAccountNotAllowed, "another"},
	} {
		service := auth.NewService(
			auth.Config{AuthRateLimit: 100, AllowedSubs: []string{tc.allowed}}, auth.NewPGStore(e.pool), logger, nil,
		)
		w := httptest.NewRecorder()
		transport.New(logger, e.h, transport.WithAuth(service)).API.ServeHTTP(w, r)
		requireError(t, w, http.StatusForbidden, tc.code)
	}
	assert.Equal(t, http.StatusOK, send(http.MethodGet, "/api/me", "").Code)
}

// sendLogged sends requests of the user of ctx over HTTP to a handler which logs into logs.
func (e jobsEnv) sendLogged(ctx context.Context, t *testing.T, logs io.Writer) sender {
	t.Helper()

	user, ok := auth.SessionFromContext(ctx)
	require.True(t, ok)
	logger := logging.New(logs)
	loadedRules, err := rules.Load()
	require.NoError(t, err)
	service := briefing.NewService(e.pool, loadedRules, nil, nil, "test", logger)
	servers := transport.New(logger, api.NewHandler(e.pool, logger).WithBriefingService(service))

	return func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(auth.WithSession(context.Background(), user), method, path,
			strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		servers.API.ServeHTTP(w, r)
		return w
	}
}

func TestErrors_DatabaseFailureIsAnInternalError(t *testing.T) {
	const (
		homeBase = "failed to look up the home base"
		label    = "failed to load registration label"
	)
	for name, tc := range map[string]struct {
		revoke             string
		method, path, body string
		cause              string
	}{
		"home base of a saved profile": {
			`SELECT ON reference.aerodrome`, http.MethodPut, "/api/profiles/pilot",
			`{"base_rev_no": 1, "home_base": "LZZ1", "night_vfr_privilege": false}`, homeBase,
		},
		"home base of an imported profile": {
			`SELECT ON reference.aerodrome`, http.MethodPost, "/api/imports", pilotDocument, homeBase,
		},
		"reference data of the account": {
			`SELECT ON reference.source_manifest`, http.MethodGet, "/api/me", "", "failed to load seed manifest",
		},
		// the label also reads the type of the aircraft
		"aircraft of a flight":        {`SELECT ON app.aircraft_type`, http.MethodGet, "", "", label},
		"aircraft of the flight list": {`SELECT ON app.aircraft_type`, http.MethodGet, "/api/flights", "", label},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobsEnv(t, nil)
			var logs bytes.Buffer
			send := e.sendLogged(e.ctx, t, &logs)
			if tc.method == http.MethodGet && tc.path != "/api/me" {
				registration := e.createAircraft(t, "ZZT", "ZZ-TS1", true, true, sampleAircraftTypeData(17))
				flight := queueCreate(e.ctx, t, e.h, api.CreateFlightRequest{
					TargetAerodrome: "LZZ1", EtdUtc: e.etd, RegistrationId: &registration,
				})
				if tc.path == "" {
					tc.path = "/api/flights/" + flight.Id.String()
				}
			}
			asOwner(t, `REVOKE `+tc.revoke+` FROM flight_briefing_app`)

			w := send(tc.method, tc.path, tc.body)

			assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
			assert.Contains(t, logs.String(), tc.cause)
		})
	}
}

func TestErrors_LogLinesCarryTheRequestID(t *testing.T) {
	e := newJobsEnv(t, nil)
	var logs bytes.Buffer
	send := e.sendLogged(e.ctx, t, &logs)
	asOwner(t, `REVOKE SELECT ON reference.source_manifest FROM flight_briefing_app`)

	w := send(http.MethodGet, "/api/me", "")

	require.Equal(t, http.StatusInternalServerError, w.Code)
	id := w.Header().Get("X-Request-ID")
	require.NotEmpty(t, id)
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	require.GreaterOrEqual(t, len(lines), 2, "the cause and the request")
	for _, line := range lines {
		assert.Contains(t, line, `"request_id":"`+id+`"`)
		assert.Equal(t, 1, strings.Count(line, `"request_id"`), line)
	}
}

func TestErrors_RejectedImportWithoutImportLog(t *testing.T) {
	e := newJobsEnv(t, nil)
	send := e.signIn(e.ctx, t, "rejected")
	asOwner(t, `REVOKE INSERT ON app.import FROM flight_briefing_app`)

	for name, document := range map[string]string{
		"not of the announced kind": strings.Replace(pilotDocument, "kind: pilot", "kind: minima", 1),
		"invalid display setting":   strings.Replace(pilotDocument, `"}`, `display:\n  etd_default_rule: never\n"}`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			w := send(http.MethodPost, "/api/imports", document)

			require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
			var answer api.ImportResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
			assert.Nil(t, answer.ImportId)
			assert.Equal(t, api.ImportResultRejected, answer.Result)
			assert.NotEmpty(t, answer.Messages)
		})
	}
}

func TestSession_RevokedIsCleanedUp(t *testing.T) {
	e := newJobsEnv(t, nil)
	user, ok := auth.SessionFromContext(e.ctx)
	require.True(t, ok)
	store := auth.NewPGStore(e.pool)
	later := time.Now().Add(720 * time.Hour)
	session, err := store.CreateSession(e.ctx, auth.CreateSessionInput{
		UserID: user.UserID, TokenHash: "revoked", CSRFToken: "csrf", ExpiresAt: later, HardExpiresAt: later,
	})
	require.NoError(t, err)

	require.NoError(t, store.RevokeSession(e.ctx, session.ID, user.UserID))
	// a request which was under way must not extend it again
	_ = store.TouchSession(e.ctx, session.ID, user.UserID, later)

	var expired bool
	require.NoError(t, e.pool.QueryRow(e.ctx,
		`SELECT expires_at <= now() FROM app.session WHERE token_hash = 'revoked'`).Scan(&expired))
	assert.True(t, expired, "the next cleanup deletes it")
}
