package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

const (
	lockWait = 5 * time.Second
	lockPoll = 10 * time.Millisecond
)

type integrityEnv struct {
	app    *pgxpool.Pool
	owner  *pgxpool.Pool
	userID uuid.UUID
	ctx    context.Context
	h      api.Handler
}

func newIntegrityEnv(t *testing.T) integrityEnv {
	t.Helper()

	app := openIntegrationPools(t)
	owner, err := db.OpenPool(context.Background(), os.Getenv("DB_OWNER_URL"))
	require.NoError(t, err)
	t.Cleanup(owner.Close)

	user, err := auth.NewPGStore(app).UpsertUserAndBootstrap(
		context.Background(), "sub-integrity", "integrity@example.test")
	require.NoError(t, err)
	return integrityEnv{
		app:    app,
		owner:  owner,
		userID: user.ID,
		ctx: auth.WithSession(context.Background(), auth.Session{
			ID: uuid.Must(uuid.NewV7()), UserID: user.ID, OIDCSub: user.OIDCSub, Email: user.Email,
		}),
		h: api.NewHandler(app, logging.New(io.Discard)),
	}
}

func (e integrityEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	_, err := e.owner.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

// aircraft creates a type and a registration, both with one unverified revision.
func (e integrityEnv) aircraft(t *testing.T) (uuid.UUID, uuid.UUID) {
	t.Helper()

	typeResp, err := e.h.CreateAircraftType(e.ctx, api.CreateAircraftTypeRequestObject{
		Body: &api.AircraftTypeUpsert{Code: "TST-INT", Name: "Test Type", Data: sampleAircraftTypeData(17)},
	})
	require.NoError(t, err)
	created, ok := typeResp.(api.CreateAircraftType201JSONResponse)
	require.True(t, ok)
	regResp, err := e.h.CreateRegistration(e.ctx, api.CreateRegistrationRequestObject{
		Body: &api.RegistrationUpsert{
			Registration: "TST-REG", TypeId: created.Id, Active: true, Data: sampleRegistrationData(720),
		},
	})
	require.NoError(t, err)
	reg, ok := regResp.(api.CreateRegistration201JSONResponse)
	require.True(t, ok)
	return created.Id, reg.Id
}

// whileUncommitted runs call while another connection holds the changes of write, commits them as soon as
// call waits for a lock of that connection, and returns the answer of call.
func whileUncommitted[T any](
	t *testing.T,
	e integrityEnv,
	pool *pgxpool.Pool,
	write func(ctx context.Context, tx pgx.Tx),
	call func() (T, error),
) T {
	t.Helper()

	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	var pid int32
	require.NoError(t, tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	write(ctx, tx)

	done := make(chan T, 1)
	go func() {
		response, callErr := call()
		assert.NoError(t, callErr)
		done <- response
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		err = e.owner.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked)
		return err == nil && (blocked || len(done) > 0)
	}, lockWait, lockPoll)
	require.NoError(t, tx.Commit(ctx))
	return <-done
}

func TestAPI_ConfirmWaitsForTheAircraft(t *testing.T) {
	e := newIntegrityEnv(t)
	typeID, regID := e.aircraft(t)

	confirmType := func() (api.ConfirmAircraftTypeRevisionResponseObject, error) {
		return e.h.ConfirmAircraftTypeRevision(e.ctx,
			api.ConfirmAircraftTypeRevisionRequestObject{Id: typeID, Rev: 1})
	}
	confirmReg := func() (api.ConfirmRegistrationRevisionResponseObject, error) {
		return e.h.ConfirmRegistrationRevision(e.ctx,
			api.ConfirmRegistrationRevisionRequestObject{Id: regID, Rev: 1})
	}

	t.Run("a new type revision wins", func(t *testing.T) {
		got := whileUncommitted(t, e, e.app, func(ctx context.Context, tx pgx.Tx) {
			q := sqlc.New(tx)
			_, err := q.GetAircraftTypeByIDForNoKeyUpdate(ctx,
				sqlc.GetAircraftTypeByIDForNoKeyUpdateParams{ID: typeID, UserID: e.userID})
			require.NoError(t, err)
			_, err = q.CreateAircraftTypeRevision(ctx, sqlc.CreateAircraftTypeRevisionParams{
				ID: uuid.Must(uuid.NewV7()), TypeID: typeID, Code: "TST-INT", Name: "Test Type",
				Data: []byte(`{}`), DataHash: "second",
			})
			require.NoError(t, err)
		}, confirmType)

		assert.IsType(t, api.ConfirmAircraftTypeRevision409JSONResponse{}, got)
	})

	t.Run("a deleted registration is not found", func(t *testing.T) {
		got := whileUncommitted(t, e, e.app, func(ctx context.Context, tx pgx.Tx) {
			q := sqlc.New(tx)
			params := sqlc.GetRegistrationByIDForUpdateParams{ID: regID, UserID: e.userID}
			_, err := q.GetRegistrationByIDForUpdate(ctx, params)
			require.NoError(t, err)
			_, err = q.SoftDeleteRegistration(ctx, sqlc.SoftDeleteRegistrationParams{ID: regID, UserID: e.userID})
			require.NoError(t, err)
		}, confirmReg)

		assert.IsType(t, api.ConfirmRegistrationRevision404JSONResponse{}, got)
	})

	t.Run("a deleted type is not found", func(t *testing.T) {
		got := whileUncommitted(t, e, e.app, func(ctx context.Context, tx pgx.Tx) {
			q := sqlc.New(tx)
			params := sqlc.GetAircraftTypeByIDForUpdateParams{ID: typeID, UserID: e.userID}
			_, err := q.GetAircraftTypeByIDForUpdate(ctx, params)
			require.NoError(t, err)
			_, err = q.SoftDeleteAircraftType(ctx, sqlc.SoftDeleteAircraftTypeParams{ID: typeID, UserID: e.userID})
			require.NoError(t, err)
		}, confirmType)

		assert.IsType(t, api.ConfirmAircraftTypeRevision404JSONResponse{}, got)
	})
}

func TestAPI_AircraftWithoutRevisionIsNeverAnswered(t *testing.T) {
	e := newIntegrityEnv(t)
	typeID, regID := e.aircraft(t)
	e.exec(t, `DELETE FROM app.registration_revision WHERE registration_id = $1`, regID)

	reg, err := e.h.GetRegistration(e.ctx, api.GetRegistrationRequestObject{Id: regID})
	require.NoError(t, err)
	assert.IsType(t, api.GetRegistration404JSONResponse{}, reg)
	regs, err := e.h.ListRegistrations(e.ctx, api.ListRegistrationsRequestObject{})
	require.NoError(t, err)
	assert.IsType(t, api.ListRegistrationsdefaultJSONResponse{}, regs)

	e.exec(t, `DELETE FROM app.aircraft_type_revision WHERE type_id = $1`, typeID)
	got, err := e.h.GetAircraftType(e.ctx, api.GetAircraftTypeRequestObject{Id: typeID})
	require.NoError(t, err)
	assert.IsType(t, api.GetAircraftType404JSONResponse{}, got)
	types, err := e.h.ListAircraftTypes(e.ctx, api.ListAircraftTypesRequestObject{})
	require.NoError(t, err)
	assert.IsType(t, api.ListAircraftTypesdefaultJSONResponse{}, types)

	created, err := e.h.CreateRegistration(e.ctx, api.CreateRegistrationRequestObject{
		Body: &api.CreateRegistrationJSONRequestBody{TypeId: typeID, Registration: "TST-REG"},
	})
	require.NoError(t, err)
	notCreated, ok := created.(api.CreateRegistration404JSONResponse)
	require.True(t, ok, "%T", created)
	require.NotNil(t, notCreated.Code)
	assert.Equal(t, api.ErrorCodeAircraftTypeNotFound, *notCreated.Code)

	imported, err := e.h.CreateImport(e.ctx, api.CreateImportRequestObject{Body: &api.ImportRequest{
		Kind: api.Registration,
		Document: `format_version: 1
kind: registration
registration: TST-NEW
type_code: TST-INT
weight_and_balance:
  empty_mass_kg: 720
  empty_arm_m: 2.21
`,
	}})
	require.NoError(t, err)
	rejected, ok := imported.(api.CreateImport422JSONResponse)
	require.True(t, ok, "%T", imported)
	require.NotEmpty(t, rejected.Messages)
	assert.Equal(t, "unknown_aircraft_type", rejected.Messages[0].Code)

	update := func(id uuid.UUID) api.UpdateRegistration404JSONResponse {
		response, updateErr := e.h.UpdateRegistration(e.ctx, api.UpdateRegistrationRequestObject{
			Id:   id,
			Body: &api.UpdateRegistrationJSONRequestBody{TypeId: typeID, Registration: "TST-REG", BaseRevNo: 1},
		})
		require.NoError(t, updateErr)
		notUpdated, isNotFound := response.(api.UpdateRegistration404JSONResponse)
		require.True(t, isNotFound, "%T", response)
		return notUpdated
	}
	code := update(regID).Code
	require.NotNil(t, code)
	assert.Equal(t, api.ErrorCodeAircraftTypeNotFound, *code)
	// the missing aircraft of the path comes first
	assert.Nil(t, update(uuid.New()).Code)
}

func TestAPI_AerodromeSearchTakesCharactersAsTheyAre(t *testing.T) {
	e := newIntegrityEnv(t)
	search := func(q string) []string {
		response, err := e.h.ListAerodromes(e.ctx, api.ListAerodromesRequestObject{
			Params: api.ListAerodromesParams{Q: &q},
		})
		require.NoError(t, err)
		list, ok := response.(api.ListAerodromes200JSONResponse)
		require.True(t, ok)
		found := []string{}
		for _, item := range list.Items {
			found = append(found, item.Icao)
		}
		return found
	}

	for _, q := range []string{"%", "_", `\`, "LZ_1"} {
		assert.Empty(t, search(q), q)
	}
	assert.Contains(t, search("lzz"), "LZZ1")
	e.exec(t, `UPDATE reference.aerodrome SET name = 'Field 100% _A\B' WHERE icao = 'LZZ1'`)
	for _, q := range []string{"%", "_", `\`, "100% _a\\b"} {
		assert.Equal(t, []string{"LZZ1"}, search(q), q)
	}
}

func TestAPI_AerodromeAnswersComeFromOneState(t *testing.T) {
	e := newIntegrityEnv(t)

	t.Run("detail", func(t *testing.T) {
		before := whileUncommitted(t, e, e.owner, func(ctx context.Context, tx pgx.Tx) {
			_, err := tx.Exec(ctx, `LOCK TABLE reference.runway IN ACCESS EXCLUSIVE MODE`)
			require.NoError(t, err)
			_, err = tx.Exec(ctx, `UPDATE reference.runway SET remarks = 'changed'`)
			require.NoError(t, err)
		}, func() (api.GetAerodromeResponseObject, error) {
			return e.h.GetAerodrome(e.ctx, api.GetAerodromeRequestObject{Icao: "LZZ1"})
		})

		got, ok := before.(api.GetAerodrome200JSONResponse)
		require.True(t, ok)
		require.NotEmpty(t, got.Runways)
		for _, runway := range got.Runways {
			if runway.Remarks != nil {
				assert.NotEqual(t, "changed", *runway.Remarks)
			}
		}
	})

	t.Run("list", func(t *testing.T) {
		before := whileUncommitted(t, e, e.owner, func(ctx context.Context, tx pgx.Tx) {
			_, err := tx.Exec(ctx, `LOCK TABLE reference.reference_version IN ACCESS EXCLUSIVE MODE`)
			require.NoError(t, err)
			_, err = tx.Exec(ctx, `UPDATE reference.source_manifest SET edition = 'changed' WHERE source = 'seed'`)
			require.NoError(t, err)
		}, func() (api.ListAerodromesResponseObject, error) {
			return e.h.ListAerodromes(e.ctx, api.ListAerodromesRequestObject{})
		})

		got, ok := before.(api.ListAerodromes200JSONResponse)
		require.True(t, ok)
		assert.NotEqual(t, "changed", got.Reference.Edition)
	})
}

func TestAPI_SettingsNullRemoves(t *testing.T) {
	e := newIntegrityEnv(t)
	_, regID := e.aircraft(t)
	patch := func(body string) api.Settings {
		var request api.SettingsPatch
		require.NoError(t, json.Unmarshal([]byte(body), &request))
		response, err := e.h.PatchSettings(e.ctx, api.PatchSettingsRequestObject{Body: &request})
		require.NoError(t, err)
		got, ok := response.(api.PatchSettings200JSONResponse)
		require.True(t, ok)
		return api.Settings(got)
	}

	set := patch(`{"preferred_registration_id":"` + regID.String() +
		`","etd_before_min_default":30,"etd_after_min_default":0}`)
	kept := patch(`{"theme":"dark"}`)
	removed := patch(`{"preferred_registration_id":null,"etd_before_min_default":null,"etd_after_min_default":null}`)

	for _, got := range []api.Settings{set, kept} {
		assert.Equal(t, &regID, got.PreferredRegistrationId)
		assert.Equal(t, intPtr(30), got.EtdBeforeMinDefault)
		assert.Equal(t, intPtr(0), got.EtdAfterMinDefault)
	}
	assert.Nil(t, removed.PreferredRegistrationId)
	assert.Nil(t, removed.EtdBeforeMinDefault)
	assert.Nil(t, removed.EtdAfterMinDefault)
}

// shortLimitPool is a pool like the one of the app whose transactions PostgreSQL ends after 200 ms.
func shortLimitPool(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["transaction_timeout"] = "200"
	short, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(short.Close)
	return short
}

func TestAPI_LimitOfASingleStatementAnswers503(t *testing.T) {
	e := newIntegrityEnv(t)
	e.exec(t, `DELETE FROM app.settings WHERE user_id = $1`, e.userID)
	h := api.NewHandler(shortLimitPool(t, e.app), logging.New(io.Discard))

	ctx := context.Background()
	blocker, err := e.owner.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(ctx) }()
	// the settings can be read, but the statement which creates the missing row waits
	_, err = blocker.Exec(ctx, `LOCK TABLE app.settings IN EXCLUSIVE MODE`)
	require.NoError(t, err)

	response, err := h.GetSettings(e.ctx, api.GetSettingsRequestObject{})

	require.NoError(t, err)
	got, ok := response.(api.GetSettingsdefaultJSONResponse)
	require.True(t, ok)
	assert.Equal(t, http.StatusServiceUnavailable, got.StatusCode)
}

func TestAPI_RegistrationReadsCreateNoSettings(t *testing.T) {
	e := newIntegrityEnv(t)
	_, registrationID := e.aircraft(t)
	e.exec(t, `DELETE FROM app.settings WHERE user_id = $1`, e.userID)

	listed, err := e.h.ListRegistrations(e.ctx, api.ListRegistrationsRequestObject{})
	require.NoError(t, err)
	list, ok := listed.(api.ListRegistrations200JSONResponse)
	require.True(t, ok)
	assert.Nil(t, list.PreferredRegistrationId)
	read, err := e.h.GetRegistration(e.ctx, api.GetRegistrationRequestObject{Id: registrationID})
	require.NoError(t, err)
	detail, ok := read.(api.GetRegistration200JSONResponse)
	require.True(t, ok)
	assert.False(t, detail.IsPreferred)

	var rows int
	require.NoError(t, e.owner.QueryRow(context.Background(),
		`SELECT count(*) FROM app.settings WHERE user_id = $1`, e.userID).Scan(&rows))
	assert.Zero(t, rows)
}

func TestAPI_TransactionLimitAnswers503(t *testing.T) {
	e := newIntegrityEnv(t)
	typeID, _ := e.aircraft(t)
	var logs bytes.Buffer
	h := api.NewHandler(shortLimitPool(t, e.app), logging.New(&logs))

	ctx := context.Background()
	blocker, err := e.owner.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(ctx) }()
	_, err = blocker.Exec(ctx, `SELECT id FROM app.aircraft_type WHERE id = $1 FOR UPDATE`, typeID)
	require.NoError(t, err)

	response, err := h.DeleteAircraftType(e.ctx, api.DeleteAircraftTypeRequestObject{Id: typeID})

	require.NoError(t, err)
	got, ok := response.(api.DeleteAircraftTypedefaultJSONResponse)
	require.True(t, ok)
	assert.Equal(t, http.StatusServiceUnavailable, got.StatusCode)
	assert.Equal(t, api.Error{Message: http.StatusText(http.StatusServiceUnavailable)}, got.Body)
	assert.Contains(t, logs.String(), db.ErrTxLimit.Error())
}

// deleteTracer runs remove once, before the first statement which holds query.
type deleteTracer struct {
	once   sync.Once
	query  string
	remove func()
}

func (d *deleteTracer) TraceQueryStart(
	ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData,
) context.Context {
	if strings.Contains(data.SQL, d.query) {
		d.once.Do(d.remove)
	}
	return ctx
}

func (d *deleteTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestAPI_AircraftDeletedWhileAFlightIsCreated(t *testing.T) {
	for name, query := range map[string]string{
		"before its type revision is read":         "GetLatestAircraftTypeRevisionIncludingDeleted",
		"before its registration revision is read": "GetLatestRegistrationRevisionIncludingDeleted",
	} {
		t.Run(name, func(t *testing.T) {
			e := newIntegrityEnv(t)
			typeID, regID := e.aircraft(t)
			config := e.app.Config()
			config.ConnConfig.Tracer = &deleteTracer{query: query, remove: func() {
				deleted, err := e.h.DeleteRegistration(e.ctx, api.DeleteRegistrationRequestObject{Id: regID})
				require.NoError(t, err)
				assert.IsType(t, api.DeleteRegistration204Response{}, deleted)
				deletedType, err := e.h.DeleteAircraftType(e.ctx, api.DeleteAircraftTypeRequestObject{Id: typeID})
				require.NoError(t, err)
				assert.IsType(t, api.DeleteAircraftType204Response{}, deletedType)
			}}
			traced, err := pgxpool.NewWithConfig(context.Background(), config)
			require.NoError(t, err)
			t.Cleanup(traced.Close)
			loadedRules, err := rules.Load()
			require.NoError(t, err)
			svc := briefing.NewService(traced, loadedRules, nil, nil, "test", logging.New(io.Discard))
			h := withJobs(t, api.NewHandler(traced, logging.New(io.Discard)), svc)
			response, err := h.CreateFlight(e.ctx, api.CreateFlightRequestObject{Body: &api.CreateFlightRequest{
				TargetAerodrome: "LZZ1", EtdUtc: time.Now().Add(2 * time.Hour), RegistrationId: &regID,
			}})

			require.NoError(t, err)
			notFound, ok := response.(api.CreateFlight404JSONResponse)
			require.True(t, ok, "%T", response)
			require.NotNil(t, notFound.Code)
			assert.Equal(t, api.ErrorCodeRegistrationNotFound, *notFound.Code)
		})
	}
}
