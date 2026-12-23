package main_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mainpkg "github.com/muhlba91/flight-briefing-backend/cmd/flight-briefing-backend"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func invokeReadyz(t *testing.T, handler echo.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()

	e := echo.New()
	e.GET("/readyz", handler)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestReadyzCheckHandler(t *testing.T) {
	t.Parallel()

	logger := logging.New(io.Discard)

	t.Run("returns 200 when check succeeds", func(t *testing.T) {
		t.Parallel()

		rec := invokeReadyz(t, mainpkg.ReadyzCheckHandler(logger, func(context.Context) error {
			return nil
		}))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"status":"ok"}`, rec.Body.String())
	})

	t.Run("returns 503 when schema is older than required", func(t *testing.T) {
		t.Parallel()

		rec := invokeReadyz(t, mainpkg.ReadyzCheckHandler(logger, func(context.Context) error {
			return db.ErrSchemaNotReady
		}))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.JSONEq(t, `{"message":"Service Unavailable"}`, rec.Body.String())
	})

	t.Run("returns 503 on database error", func(t *testing.T) {
		t.Parallel()

		rec := invokeReadyz(t, mainpkg.ReadyzCheckHandler(logger, func(context.Context) error {
			return errors.New("connection refused")
		}))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.JSONEq(t, `{"message":"Service Unavailable"}`, rec.Body.String())
	})
}

func TestReadyzHandler_SchemaReadiness(t *testing.T) {
	ownerURL := os.Getenv("DB_OWNER_URL")
	appURL := os.Getenv("DB_APP_URL")
	if ownerURL == "" || appURL == "" {
		if os.Getenv("CI") == "true" {
			require.FailNow(t, "DB_OWNER_URL and DB_APP_URL must be set in CI")
		}
		t.Skip("DB_OWNER_URL and DB_APP_URL not set; skipping PostgreSQL readiness test")
	}
	require.NoError(t, db.ValidateTestDatabaseURL(ownerURL))
	require.NoError(t, db.ValidateTestDatabaseURL(appURL))

	ctx := context.Background()
	ownerPool, err := db.OpenPool(ctx, ownerURL)
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)
	if pingErr := db.Ping(ctx, ownerPool); pingErr != nil {
		if os.Getenv("CI") == "true" {
			require.NoError(t, pingErr)
		}
		t.Skipf("PostgreSQL not reachable locally (%v); skipping readiness test", pingErr)
	}

	appPool, err := db.OpenPool(ctx, appURL)
	require.NoError(t, err)
	t.Cleanup(appPool.Close)
	require.NoError(t, db.Ping(ctx, appPool))

	_, err = ownerPool.Exec(ctx, `
		DROP SCHEMA IF EXISTS app CASCADE;
		DROP SCHEMA IF EXISTS reference CASCADE;
		DROP TABLE IF EXISTS public.goose_db_version;
	`)
	require.NoError(t, err)

	logger := logging.New(io.Discard)
	handler := mainpkg.ReadyzHandler(logger, appPool)

	// before migrations, /readyz returns 503
	rec := invokeReadyz(t, handler)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	require.NoError(t, db.Migrate(ctx, ownerURL, logger))
	required, err := db.RequiredSchemaVersion()
	require.NoError(t, err)

	// equal schema version returns 200
	rec = invokeReadyz(t, handler)
	assert.Equal(t, http.StatusOK, rec.Code)

	// newer schema version returns 200
	const futureVersion int64 = 9999
	_, err = ownerPool.Exec(
		ctx,
		`INSERT INTO public.goose_db_version (version_id, is_applied) VALUES ($1, true)`,
		futureVersion,
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = ownerPool.Exec(
			context.Background(),
			`DELETE FROM public.goose_db_version WHERE version_id = $1`,
			futureVersion,
		)
	})
	rec = invokeReadyz(t, handler)
	assert.Equal(t, http.StatusOK, rec.Code)

	// older schema version returns 503
	_, err = ownerPool.Exec(
		ctx,
		`DELETE FROM public.goose_db_version WHERE version_id = $1`,
		futureVersion,
	)
	require.NoError(t, err)
	_, err = ownerPool.Exec(
		ctx,
		`UPDATE public.goose_db_version SET is_applied = false WHERE version_id = $1`,
		required,
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = ownerPool.Exec(
			context.Background(),
			`UPDATE public.goose_db_version SET is_applied = true WHERE version_id = $1`,
			required,
		)
	})
	rec = invokeReadyz(t, handler)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestServeWithWorker(t *testing.T) {
	t.Parallel()

	t.Run("a signal stops the worker before serving drains", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var order []string
		err := mainpkg.ServeWithWorker(ctx,
			func(workerCtx context.Context) {
				<-workerCtx.Done()
				order = append(order, "worker")
			},
			func(serveCtx context.Context) error {
				<-serveCtx.Done()
				order = append(order, "servers")
				return nil
			},
		)
		require.NoError(t, err)
		assert.Equal(t, []string{"worker", "servers"}, order)
	})

	t.Run("a failing server stops the worker", func(t *testing.T) {
		t.Parallel()

		failure := errors.New("listener failed")
		stopped := false
		err := mainpkg.ServeWithWorker(context.Background(),
			func(workerCtx context.Context) {
				<-workerCtx.Done()
				stopped = true
			},
			func(context.Context) error { return failure },
		)
		require.ErrorIs(t, err, failure)
		assert.True(t, stopped)
	})
}
