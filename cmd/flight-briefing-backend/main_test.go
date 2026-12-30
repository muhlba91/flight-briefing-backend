package main_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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

// openTestPools returns the URL and the pool of the owner and the pool of the app of the test database.
func openTestPools(t *testing.T) (string, *pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()

	ownerURL := os.Getenv("DB_OWNER_URL")
	appURL := os.Getenv("DB_APP_URL")
	if ownerURL == "" || appURL == "" {
		if os.Getenv("CI") == "true" {
			require.FailNow(t, "DB_OWNER_URL and DB_APP_URL must be set in CI")
		}
		t.Skip("DB_OWNER_URL and DB_APP_URL not set; skipping PostgreSQL test")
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
		t.Skipf("PostgreSQL not reachable locally (%v); skipping test", pingErr)
	}

	appPool, err := db.OpenPool(ctx, appURL)
	require.NoError(t, err)
	t.Cleanup(appPool.Close)
	require.NoError(t, db.Ping(ctx, appPool))
	return ownerURL, ownerPool, appPool
}

// resetTestSchemas drops everything the migrations create.
func resetTestSchemas(ctx context.Context, t *testing.T, ownerPool *pgxpool.Pool) {
	t.Helper()

	_, err := ownerPool.Exec(ctx, `
		DROP SCHEMA IF EXISTS app CASCADE;
		DROP SCHEMA IF EXISTS reference CASCADE;
		DROP TABLE IF EXISTS public.goose_db_version;
	`)
	require.NoError(t, err)
}

func TestReadyzHandler_SchemaReadiness(t *testing.T) {
	ownerURL, ownerPool, appPool := openTestPools(t)
	ctx := context.Background()

	resetTestSchemas(ctx, t, ownerPool)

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

func TestRun_SeedCheckRefusalLeavesStdoutEmpty(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "seed.yaml")
	require.NoError(t, os.WriteFile(file, []byte("source: seed\nstatus: draft\n"), 0o600))
	var stdout, stderr bytes.Buffer

	logOutput, err := mainpkg.Run(context.Background(), []string{"seed", "--check", "--file", file}, &stdout, &stderr)

	require.ErrorIs(t, err, db.ErrInvalidSeedData)
	assert.Same(t, &stderr, logOutput)
	assert.Empty(t, stdout.String())
}

func TestRun_SeedCheckWritesTheReportToStdout(t *testing.T) {
	t.Setenv("LOG_LEVEL", "info")
	ownerURL, ownerPool, _ := openTestPools(t)
	ctx := context.Background()
	resetTestSchemas(ctx, t, ownerPool)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	var stdout, stderr bytes.Buffer

	_, err := mainpkg.Run(ctx, []string{
		"seed", "--check", "--database-owner-url", ownerURL,
		"--file", filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"),
	}, &stdout, &stderr)

	require.NoError(t, err)
	assert.Contains(t, stdout.String(), "no seed is loaded\nedition: 261225-dev-r2\n")
	assert.NotContains(t, stdout.String(), "{")
	assert.Contains(t, stderr.String(), `"msg":"checking reference seed"`)
}

func TestRun_SeedCheckFlagErrorsGoToStderr(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"seed", "--check", "--nope"},
		{"seed", "--nope", "--check=true"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer

			logOutput, err := mainpkg.Run(context.Background(), args, &stdout, &stderr)

			require.Error(t, err)
			assert.Same(t, &stderr, logOutput)
			assert.Empty(t, stdout.String())
		})
	}

	var stdout, stderr bytes.Buffer
	logOutput, err := mainpkg.Run(context.Background(), []string{"seed", "--nope"}, &stdout, &stderr)
	require.Error(t, err)
	assert.Same(t, &stdout, logOutput)
}

// serveLog serves for a moment with an unreachable database and returns what was logged.
func serveLog(t *testing.T, poolSize string, args ...string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var stdout bytes.Buffer
	_, err := mainpkg.Run(ctx, append([]string{
		"serve",
		"--api-address=127.0.0.1:0",
		"--internal-address=127.0.0.1:0",
		"--database-app-url=postgres://app@127.0.0.1:1/flight_briefing_test?sslmode=disable&pool_max_conns=" + poolSize,
	}, args...), &stdout, io.Discard)
	require.NoError(t, err)
	return stdout.String()
}

func TestRun_ServeWarnsOfASmallPool(t *testing.T) {
	t.Parallel()

	const warning = "database pool is smaller than the job workers need"

	assert.Contains(t, serveLog(t, "9", "--job-workers=2"), warning)
	assert.NotContains(t, serveLog(t, "10", "--job-workers=2"), warning)
	assert.Contains(t, serveLog(t, "11", "--job-workers=3"), warning)
	assert.NotContains(t, serveLog(t, "12", "--job-workers=3"), warning)
}

// freeAddress returns a loopback address which nothing listens on.
func freeAddress(t *testing.T) string {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())
	return listener.Addr().String()
}

func TestRun_ServeTrustsTheNamedProxies(t *testing.T) {
	t.Parallel()

	address := freeAddress(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := mainpkg.Run(ctx, []string{
			"serve",
			"--api-address=" + address,
			"--internal-address=127.0.0.1:0",
			"--database-app-url=postgres://app@127.0.0.1:1/flight_briefing_test?sslmode=disable",
			"--auth-rate-limit=1",
			// replaces loopback, so that the forwarded addresses of this test do not count
			"--trusted-proxies=192.0.2.0/24",
		}, io.Discard, io.Discard)
		done <- err
	}()
	defer func() {
		cancel()
		require.NoError(t, <-done)
	}()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	login := func(forwarded string) string {
		var location string
		require.Eventually(t, func() bool {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/api/auth/login", nil)
			if err != nil {
				return false
			}
			req.Header.Set("X-Forwarded-For", forwarded)
			resp, err := client.Do(req)
			if err != nil {
				return false
			}
			location = resp.Header.Get("Location")
			return resp.Body.Close() == nil
		}, 5*time.Second, 10*time.Millisecond)
		return location
	}

	assert.NotEqual(t, "/login?error=rate_limited", login("203.0.113.7"))
	assert.Equal(t, "/login?error=rate_limited", login("203.0.113.8"))
}
