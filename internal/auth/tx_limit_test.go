package auth_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

// limitPools migrates the test database and returns the owner pool and an app pool with a short limit.
func limitPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()

	ownerURL, appURL := os.Getenv("DB_OWNER_URL"), os.Getenv("DB_APP_URL")
	if ownerURL == "" || appURL == "" {
		if os.Getenv("CI") == "true" {
			require.FailNow(t, "DB_OWNER_URL and DB_APP_URL must be set in CI")
		}
		t.Skip("DB_OWNER_URL or DB_APP_URL is not set; skipping PostgreSQL integration test")
	}
	require.NoError(t, db.ValidateTestDatabaseURL(ownerURL))
	require.NoError(t, db.ValidateTestDatabaseURL(appURL))

	ctx := context.Background()
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	owner, err := db.OpenPool(ctx, ownerURL)
	require.NoError(t, err)
	t.Cleanup(owner.Close)

	cfg, err := pgxpool.ParseConfig(appURL)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["transaction_timeout"] = "200"
	short, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(short.Close)
	return owner, short
}

// lockTable holds a lock of a table until the test ends.
func lockTable(t *testing.T, owner *pgxpool.Pool, statement string) {
	t.Helper()

	ctx := context.Background()
	tx, err := owner.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	_, err = tx.Exec(ctx, statement)
	require.NoError(t, err)
}

// startLogin returns a client of the service and the callback request which completes a login.
func startLogin(t *testing.T, pool *pgxpool.Pool) (*http.Client, *http.Request) {
	t.Helper()

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	svc := auth.NewService(auth.Config{
		IssuerURL:         oidcSrv.issuer,
		ClientID:          testClientID,
		ClientSecret:      testClientSecret,
		RedirectURL:       "https://app.example.test/api/auth/callback",
		AllowedSubs:       []string{testAllowedSub},
		CookieSecure:      true,
		SessionSlidingTTL: time.Hour,
		SessionMaxTTL:     2 * time.Hour,
		AuthRateLimit:     50,
		HTTPClient:        oidcSrv.httpClient(nil),
	}, auth.NewPGStore(pool), logging.New(io.Discard), prometheus.NewRegistry())
	client := oidcSrv.httpClient(newAuthTestRouter(svc))
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

	login, err := client.Get("https://app.example.test/api/auth/login")
	require.NoError(t, err)
	_ = login.Body.Close()
	authorized, err := client.Get(login.Header.Get("Location"))
	require.NoError(t, err)
	_ = authorized.Body.Close()
	callback, err := http.NewRequest(http.MethodGet, authorized.Header.Get("Location"), nil)
	require.NoError(t, err)
	for _, cookie := range login.Cookies() {
		callback.AddCookie(cookie)
	}
	return client, callback
}

func do(t *testing.T, client *http.Client, req *http.Request) *http.Response {
	t.Helper()
	resp, err := client.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp
}

// signIn completes a login and returns requests of the new session, one which reads and one which logs out.
func signIn(t *testing.T, pool *pgxpool.Pool) (*http.Client, *http.Request, *http.Request) {
	t.Helper()

	client, callback := startLogin(t, pool)
	var session *http.Cookie
	for _, cookie := range do(t, client, callback).Cookies() {
		if cookie.Name == auth.SessionCookieName {
			session = cookie
		}
	}
	require.NotNil(t, session)

	me, err := http.NewRequest(http.MethodGet, "https://app.example.test/api/me", nil)
	require.NoError(t, err)
	me.AddCookie(session)
	resp, err := client.Do(me.Clone(context.Background()))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var body map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))

	logout, err := http.NewRequest(http.MethodPost, "https://app.example.test/api/auth/logout", nil)
	require.NoError(t, err)
	logout.AddCookie(session)
	logout.Header.Set(auth.CSRFHeaderName, body["csrf_token"])
	return client, me, logout
}

func TestService_TransactionLimit(t *testing.T) {
	owner, short := limitPools(t)

	for name, table := range map[string]string{"user": "app.app_user", "session": "app.session"} {
		t.Run("a login callback which cannot store the "+name+" can be tried again", func(t *testing.T) {
			client, callback := startLogin(t, short)
			lockTable(t, owner, "LOCK TABLE "+table+" IN EXCLUSIVE MODE")

			resp := do(t, client, callback)

			assert.Equal(t, "/login?error=login_unavailable", resp.Header.Get("Location"))
		})
	}

	for name, tc := range map[string]struct {
		lock   string
		logout bool
	}{
		"session lookup": {lock: "LOCK TABLE app.session IN ACCESS EXCLUSIVE MODE"},
		// the session can still be read, but not revoked
		"logout": {lock: "LOCK TABLE app.session IN EXCLUSIVE MODE", logout: true},
	} {
		t.Run(name+" answers 503", func(t *testing.T) {
			client, me, logout := signIn(t, short)
			lockTable(t, owner, tc.lock)

			req := me
			if tc.logout {
				req = logout
			}
			assert.Equal(t, http.StatusServiceUnavailable, do(t, client, req).StatusCode)
		})
	}
}
