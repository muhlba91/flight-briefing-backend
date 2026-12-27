package auth_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/rules"
)

const (
	testClientID     = "flight-briefing-test"
	testClientSecret = "test-client-secret"
	testAllowedSub   = "sub-allowed-pilot"
	testBlockedSub   = "sub-blocked-pilot"
	testPilotEmail   = "pilot@example.test"
	dexExpectedSub   = "CiQwMTk0YjhjMC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMDESBWxvY2Fs"
)

var errProviderUnreachable = errors.New("oidc provider unreachable")

type memStore struct {
	mu       sync.Mutex
	users    map[string]auth.User
	sessions map[string]auth.Session
	revoked  map[uuid.UUID]bool
	touched  int
	now      func() time.Time
}

func newMemStore() *memStore {
	return &memStore{
		users:    make(map[string]auth.User),
		sessions: make(map[string]auth.Session),
		revoked:  make(map[uuid.UUID]bool),
		now:      time.Now,
	}
}

func (m *memStore) UpsertUserAndBootstrap(_ context.Context, oidcSub string, email string) (auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.users[oidcSub]; ok {
		existing.Email = email
		existing.IsNew = false
		m.users[oidcSub] = existing
		return existing, nil
	}
	u := auth.User{
		ID:      uuid.Must(uuid.NewV7()),
		OIDCSub: oidcSub,
		Email:   email,
		IsNew:   true,
	}
	m.users[oidcSub] = u
	return u, nil
}

func (m *memStore) CreateSession(_ context.Context, input auth.CreateSessionInput) (auth.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var foundUser auth.User
	for _, u := range m.users {
		if u.ID == input.UserID {
			foundUser = u
			break
		}
	}
	sess := auth.Session{
		ID:            uuid.Must(uuid.NewV7()),
		UserID:        input.UserID,
		OIDCSub:       foundUser.OIDCSub,
		Email:         foundUser.Email,
		CSRFToken:     input.CSRFToken,
		LastSeenAt:    m.now().UTC(),
		ExpiresAt:     input.ExpiresAt,
		HardExpiresAt: input.HardExpiresAt,
	}
	m.sessions[input.TokenHash] = sess
	return sess, nil
}

func (m *memStore) GetActiveSession(_ context.Context, tokenHash string) (auth.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sess, ok := m.sessions[tokenHash]
	if !ok || m.revoked[sess.ID] {
		return auth.Session{}, auth.ErrSessionNotFound
	}
	return sess, nil
}

func (m *memStore) TouchSession(_ context.Context, sessionID uuid.UUID, _ uuid.UUID, newExpiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, s := range m.sessions {
		if s.ID == sessionID {
			s.ExpiresAt = newExpiresAt
			s.LastSeenAt = m.now().UTC()
			m.sessions[k] = s
			m.touched++
			return nil
		}
	}
	return nil
}

func (m *memStore) RevokeSession(_ context.Context, sessionID uuid.UUID, _ uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.revoked[sessionID] = true
	return nil
}

type inProcessTransport struct {
	routes map[string]http.Handler
	ready  *atomic.Bool
}

func (t *inProcessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.ready != nil && !t.ready.Load() && req.URL.Host == "oidc.example.test" {
		return nil, errProviderUnreachable
	}
	handler, ok := t.routes[req.URL.Host]
	if !ok {
		return nil, fmt.Errorf("unexpected host %q", req.URL.Host)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

type fakeOIDCServer struct {
	key           *rsa.PrivateKey
	kid           string
	issuer        string
	sub           string
	email         string
	emailVerified *bool
	ready         atomic.Bool
	mu            sync.Mutex
	authCodes     map[string]issuedAuthCode
	server        *httptest.Server
}

type issuedAuthCode struct {
	nonce         string
	codeChallenge string
	redirectURI   string
}

func newFakeOIDCServer(t *testing.T, sub string, initiallyReady bool) *fakeOIDCServer {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	srv := &fakeOIDCServer{
		key:       key,
		kid:       "test-rsa-key-1",
		issuer:    "https://oidc.example.test",
		sub:       sub,
		email:     testPilotEmail,
		authCodes: make(map[string]issuedAuthCode),
	}
	srv.ready.Store(initiallyReady)

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", srv.handleDiscovery)
	mux.HandleFunc("/keys", srv.handleJWKS)
	mux.HandleFunc("/authorize", srv.handleAuthorize)
	mux.HandleFunc("/token", srv.handleToken)

	srv.server = httptest.NewUnstartedServer(mux)
	return srv
}

func (f *fakeOIDCServer) httpClient(appHandler http.Handler) *http.Client {
	routes := map[string]http.Handler{
		"oidc.example.test": f.server.Config.Handler,
	}
	if appHandler != nil {
		routes["app.example.test"] = appHandler
	}
	return &http.Client{
		Transport: &inProcessTransport{
			routes: routes,
			ready:  &f.ready,
		},
	}
}

func (f *fakeOIDCServer) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                f.issuer,
		"authorization_endpoint":                f.issuer + "/authorize",
		"token_endpoint":                        f.issuer + "/token",
		"jwks_uri":                              f.issuer + "/keys",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (f *fakeOIDCServer) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	n := base64.RawURLEncoding.EncodeToString(f.key.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"keys": []map[string]any{
			{
				"kty": "RSA",
				"kid": f.kid,
				"use": "sig",
				"alg": "RS256",
				"n":   n,
				"e":   e,
			},
		},
	})
}

func (f *fakeOIDCServer) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "missing pkce s256", http.StatusBadRequest)
		return
	}
	code := "code-" + uuid.NewString()
	f.mu.Lock()
	f.authCodes[code] = issuedAuthCode{
		nonce:         q.Get("nonce"),
		codeChallenge: q.Get("code_challenge"),
		redirectURI:   q.Get("redirect_uri"),
	}
	f.mu.Unlock()

	redirectTarget, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	rq := redirectTarget.Query()
	rq.Set("code", code)
	rq.Set("state", q.Get("state"))
	redirectTarget.RawQuery = rq.Encode()
	http.Redirect(w, r, redirectTarget.String(), http.StatusFound)
}

func (f *fakeOIDCServer) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	code := r.FormValue("code")
	verifier := r.FormValue("code_verifier")

	f.mu.Lock()
	issued, ok := f.authCodes[code]
	delete(f.authCodes, code)
	f.mu.Unlock()
	if !ok {
		http.Error(w, "unknown code", http.StatusBadRequest)
		return
	}

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if challenge != issued.codeChallenge {
		http.Error(w, "invalid pkce verifier", http.StatusBadRequest)
		return
	}

	idToken, err := f.signIDToken(issued.nonce)
	if err != nil {
		http.Error(w, "signing failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "opaque-access-token",
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func (f *fakeOIDCServer) signIDToken(nonce string) (string, error) {
	header, err := json.Marshal(map[string]any{
		"alg": "RS256",
		"typ": "JWT",
		"kid": f.kid,
	})
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	claims := map[string]any{
		"iss":   f.issuer,
		"sub":   f.sub,
		"aud":   testClientID,
		"exp":   now.Add(time.Hour).Unix(),
		"iat":   now.Unix(),
		"nonce": nonce,
		"email": f.email,
	}
	if f.emailVerified != nil {
		claims["email_verified"] = *f.emailVerified
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func newAuthTestRouter(svc *auth.Service) *echo.Echo {
	e := echo.NewWithConfig(echo.Config{
		IPExtractor: echo.ExtractIPFromXFFHeader(
			echo.TrustLoopback(true),
			echo.TrustLinkLocal(true),
			echo.TrustPrivateNet(true),
		),
	})
	authMW := svc.RateLimitMiddleware()
	sessMW := svc.RequireSession()
	csrfMW := svc.RequireCSRF()

	e.GET("/api/auth/login", func(c *echo.Context) error {
		next := c.QueryParam("next")
		var nextPtr *string
		if next != "" {
			nextPtr = &next
		}
		return svc.HandleLogin(c, nextPtr)
	}, authMW)
	e.GET("/api/auth/callback", svc.HandleCallback, authMW)
	e.POST("/api/auth/logout", svc.HandleLogout, authMW, sessMW, csrfMW)

	e.GET("/api/me", func(c *echo.Context) error {
		sess, ok := auth.SessionFromContext(c.Request().Context())
		if !ok {
			return c.NoContent(http.StatusUnauthorized)
		}
		return c.JSON(http.StatusOK, map[string]any{
			"user_id":    sess.UserID.String(),
			"email":      sess.Email,
			"csrf_token": sess.CSRFToken,
		})
	}, sessMW, csrfMW)

	e.POST("/api/mutate", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"ok": "true"})
	}, sessMW, csrfMW)
	return e
}

func TestService_LazyDiscoveryRetriesAfterProviderStarts(t *testing.T) {
	t.Parallel()

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, false)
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
	}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())

	router := newAuthTestRouter(svc)

	// first login attempt while OIDC provider is unreachable fails closed and leads back to the login page
	req := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/login?error=login_unavailable", rec.Header().Get("Location"))

	// bring the OIDC provider online; next login retries discovery and succeeds
	oidcSrv.ready.Store(true)

	req2 := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusFound, rec2.Code)
	assert.Contains(t, rec2.Header().Get("Location"), "/authorize?")
}

func TestService_FullFlowCSRFAndLogout(t *testing.T) {
	t.Parallel()

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	store := newMemStore()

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
	}, store, logging.New(io.Discard), prometheus.NewRegistry())
	router := newAuthTestRouter(svc)

	client := oidcSrv.httpClient(router)
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

	// 1. unauthenticated /api/me returns 401
	meUnauth, err := client.Get("https://app.example.test/api/me")
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, meUnauth.StatusCode)
	_ = meUnauth.Body.Close()

	// 2. /api/auth/login sets Cache-Control: no-store, HttpOnly Secure SameSite=Lax fb_oidc_tx cookie and redirects
	loginResp, err := client.Get("https://app.example.test/api/auth/login?next=/flights")
	require.NoError(t, err)
	_ = loginResp.Body.Close()
	require.Equal(t, http.StatusFound, loginResp.StatusCode)
	assert.Equal(t, "no-store", loginResp.Header.Get("Cache-Control"))

	var txCookie *http.Cookie
	for _, ck := range loginResp.Cookies() {
		if ck.Name == auth.TransactionCookieName {
			txCookie = ck
		}
	}
	require.NotNil(t, txCookie)
	assert.True(t, txCookie.HttpOnly)
	assert.True(t, txCookie.Secure)
	assert.Equal(t, http.SameSiteLaxMode, txCookie.SameSite)
	assert.Equal(t, 300, txCookie.MaxAge)

	// 3. follow redirect to fake OIDC /authorize to receive callback redirect
	authResp, err := client.Get(loginResp.Header.Get("Location"))
	require.NoError(t, err)
	_ = authResp.Body.Close()
	require.Equal(t, http.StatusFound, authResp.StatusCode)

	// 4. tamper state so callback redirects to /login?error=invalid_state
	cbURL, err := url.Parse(authResp.Header.Get("Location"))
	require.NoError(t, err)
	badQ := cbURL.Query()
	badQ.Set("state", "wrong-state")
	badCB := *cbURL
	badCB.RawQuery = badQ.Encode()
	badReq, err := http.NewRequest(http.MethodGet, badCB.String(), nil)
	require.NoError(t, err)
	badReq.AddCookie(txCookie)
	badResp, err := client.Do(badReq)
	require.NoError(t, err)
	_ = badResp.Body.Close()
	assert.Equal(t, http.StatusFound, badResp.StatusCode)
	assert.Equal(t, "/login?error=invalid_state", badResp.Header.Get("Location"))
	assert.Equal(t, "no-store", badResp.Header.Get("Cache-Control"))

	// 5. valid callback clears fb_oidc_tx, sets fb_session with hard TTL MaxAge and redirects to /flights
	cbReq, err := http.NewRequest(http.MethodGet, authResp.Header.Get("Location"), nil)
	require.NoError(t, err)
	cbReq.AddCookie(txCookie)
	cbResp, err := client.Do(cbReq)
	require.NoError(t, err)
	_ = cbResp.Body.Close()
	require.Equal(t, http.StatusFound, cbResp.StatusCode)
	assert.Equal(t, "/flights", cbResp.Header.Get("Location"))
	assert.Equal(t, "no-store", cbResp.Header.Get("Cache-Control"))

	var sessCookie *http.Cookie
	var clearedTx bool
	for _, ck := range cbResp.Cookies() {
		if ck.Name == auth.SessionCookieName {
			sessCookie = ck
		}
		if ck.Name == auth.TransactionCookieName && ck.MaxAge < 0 {
			clearedTx = true
		}
	}
	require.NotNil(t, sessCookie)
	assert.True(t, clearedTx, "fb_oidc_tx cookie must be cleared after callback")
	assert.True(t, sessCookie.HttpOnly)
	assert.True(t, sessCookie.Secure)
	assert.Equal(t, http.SameSiteLaxMode, sessCookie.SameSite)
	assert.Equal(t, "/", sessCookie.Path)
	assert.Equal(t, int((2 * time.Hour).Seconds()), sessCookie.MaxAge)

	// 6. /api/me succeeds with session cookie and returns CSRF token
	meReq, err := http.NewRequest(http.MethodGet, "https://app.example.test/api/me", nil)
	require.NoError(t, err)
	meReq.AddCookie(sessCookie)
	meResp, err := client.Do(meReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, meResp.StatusCode)
	var meBody map[string]string
	require.NoError(t, json.NewDecoder(meResp.Body).Decode(&meBody))
	_ = meResp.Body.Close()
	assert.Equal(t, testPilotEmail, meBody["email"])
	require.NotEmpty(t, meBody["csrf_token"])

	// 7. mutating call without CSRF token returns 403; with CSRF token returns 200
	mutNoCSRF, err := http.NewRequest(http.MethodPost, "https://app.example.test/api/mutate", nil)
	require.NoError(t, err)
	mutNoCSRF.AddCookie(sessCookie)
	mutResp1, err := client.Do(mutNoCSRF)
	require.NoError(t, err)
	_ = mutResp1.Body.Close()
	assert.Equal(t, http.StatusForbidden, mutResp1.StatusCode)

	mutWithCSRF, err := http.NewRequest(http.MethodPost, "https://app.example.test/api/mutate", nil)
	require.NoError(t, err)
	mutWithCSRF.AddCookie(sessCookie)
	mutWithCSRF.Header.Set(auth.CSRFHeaderName, meBody["csrf_token"])
	mutResp2, err := client.Do(mutWithCSRF)
	require.NoError(t, err)
	_ = mutResp2.Body.Close()
	assert.Equal(t, http.StatusOK, mutResp2.StatusCode)

	// 8. logout without CSRF returns 403; with CSRF returns 204 and revokes session
	logoutBad, err := http.NewRequest(http.MethodPost, "https://app.example.test/api/auth/logout", nil)
	require.NoError(t, err)
	logoutBad.AddCookie(sessCookie)
	logoutBadResp, err := client.Do(logoutBad)
	require.NoError(t, err)
	_ = logoutBadResp.Body.Close()
	assert.Equal(t, http.StatusForbidden, logoutBadResp.StatusCode)

	logoutReq, err := http.NewRequest(http.MethodPost, "https://app.example.test/api/auth/logout", nil)
	require.NoError(t, err)
	logoutReq.AddCookie(sessCookie)
	logoutReq.Header.Set(auth.CSRFHeaderName, meBody["csrf_token"])
	logoutResp, err := client.Do(logoutReq)
	require.NoError(t, err)
	_ = logoutResp.Body.Close()
	assert.Equal(t, http.StatusNoContent, logoutResp.StatusCode)

	// 9. revoked session cookie is rejected on /api/me
	meAfterLogout, err := http.NewRequest(http.MethodGet, "https://app.example.test/api/me", nil)
	require.NoError(t, err)
	meAfterLogout.AddCookie(sessCookie)
	meAfterResp, err := client.Do(meAfterLogout)
	require.NoError(t, err)
	_ = meAfterResp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, meAfterResp.StatusCode)
}

func TestService_DisallowedSubRedirectsAccountNotAllowedAndLogsReason(t *testing.T) {
	t.Parallel()

	oidcSrv := newFakeOIDCServer(t, testBlockedSub, true)
	var logs bytes.Buffer

	svc := auth.NewService(auth.Config{
		IssuerURL:         oidcSrv.issuer,
		ClientID:          testClientID,
		ClientSecret:      testClientSecret,
		RedirectURL:       "https://app.example.test/api/auth/callback",
		AllowedSubs:       []string{testAllowedSub},
		CookieSecure:      false,
		SessionSlidingTTL: time.Hour,
		SessionMaxTTL:     2 * time.Hour,
		AuthRateLimit:     50,
		HTTPClient:        oidcSrv.httpClient(nil),
	}, newMemStore(), logging.New(&logs), prometheus.NewRegistry())
	router := newAuthTestRouter(svc)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := oidcSrv.httpClient(router)
	client.Jar = jar
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if req.URL.Path == "/login" {
			return http.ErrUseLastResponse
		}
		return nil
	}

	resp, err := client.Get("https://app.example.test/api/auth/login")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusFound, resp.StatusCode)
	assert.Equal(t, "/login?error=account_not_allowed", resp.Header.Get("Location"))
	assert.Contains(t, logs.String(), "sub_not_allowed")
	assert.NotContains(t, logs.String(), testPilotEmail, "logs must never contain user email")
}

func TestService_ProviderErrorRedirectsToLogin(t *testing.T) {
	t.Parallel()

	svc := auth.NewService(
		auth.Config{AuthRateLimit: 50}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry(),
	)
	router := newAuthTestRouter(svc)
	for provider, want := range map[string]string{"access_denied": "access_denied", "server_error": "auth_failed"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequestWithContext(
			context.Background(), http.MethodGet, "/api/auth/callback?error="+provider, nil,
		))

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/login?error="+want, w.Header().Get("Location"))
	}
}

func TestService_UnverifiedEmailAllowedAndEmptyEmailRejected(t *testing.T) {
	t.Parallel()

	t.Run("email_verified false still succeeds when email is present", func(t *testing.T) {
		t.Parallel()

		oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
		f := false
		oidcSrv.emailVerified = &f
		svc := auth.NewService(auth.Config{
			IssuerURL:         oidcSrv.issuer,
			ClientID:          testClientID,
			ClientSecret:      testClientSecret,
			RedirectURL:       "https://app.example.test/api/auth/callback",
			AllowedSubs:       []string{testAllowedSub},
			SessionSlidingTTL: time.Hour,
			SessionMaxTTL:     2 * time.Hour,
			AuthRateLimit:     50,
			HTTPClient:        oidcSrv.httpClient(nil),
		}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())
		router := newAuthTestRouter(svc)

		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		client := oidcSrv.httpClient(router)
		client.Jar = jar
		client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
			if req.URL.Path == "/" {
				return http.ErrUseLastResponse
			}
			return nil
		}

		resp, err := client.Get("https://app.example.test/api/auth/login")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusFound, resp.StatusCode)
		assert.Equal(t, "/", resp.Header.Get("Location"))
	})

	t.Run("empty email redirects to auth_failed", func(t *testing.T) {
		t.Parallel()

		oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
		oidcSrv.email = ""
		svc := auth.NewService(auth.Config{
			IssuerURL:         oidcSrv.issuer,
			ClientID:          testClientID,
			ClientSecret:      testClientSecret,
			RedirectURL:       "https://app.example.test/api/auth/callback",
			AllowedSubs:       []string{testAllowedSub},
			SessionSlidingTTL: time.Hour,
			SessionMaxTTL:     2 * time.Hour,
			AuthRateLimit:     50,
			HTTPClient:        oidcSrv.httpClient(nil),
		}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())
		router := newAuthTestRouter(svc)

		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		client := oidcSrv.httpClient(router)
		client.Jar = jar
		client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
			if req.URL.Path == "/login" {
				return http.ErrUseLastResponse
			}
			return nil
		}

		resp, err := client.Get("https://app.example.test/api/auth/login")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusFound, resp.StatusCode)
		assert.Equal(t, "/login?error=auth_failed", resp.Header.Get("Location"))
	})
}

func TestService_AllowListCheckedOnEverySessionLookup(t *testing.T) {
	t.Parallel()

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	store := newMemStore()

	svcAllowed := auth.NewService(auth.Config{
		IssuerURL:         oidcSrv.issuer,
		ClientID:          testClientID,
		ClientSecret:      testClientSecret,
		RedirectURL:       "https://app.example.test/api/auth/callback",
		AllowedSubs:       []string{testAllowedSub},
		SessionSlidingTTL: time.Hour,
		SessionMaxTTL:     2 * time.Hour,
		AuthRateLimit:     50,
		HTTPClient:        oidcSrv.httpClient(nil),
	}, store, logging.New(io.Discard), prometheus.NewRegistry())
	routerAllowed := newAuthTestRouter(svcAllowed)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := oidcSrv.httpClient(routerAllowed)
	client.Jar = jar
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if req.URL.Path == "/" {
			return http.ErrUseLastResponse
		}
		return nil
	}

	loginResp, err := client.Get("https://app.example.test/api/auth/login")
	require.NoError(t, err)
	_ = loginResp.Body.Close()

	// existing session works while sub is in allow-list
	meOK, err := client.Get("https://app.example.test/api/me")
	require.NoError(t, err)
	_ = meOK.Body.Close()
	assert.Equal(t, http.StatusOK, meOK.StatusCode)

	// remove sub from allow-list on restarted service sharing the same session store
	svcRevoked := auth.NewService(auth.Config{
		IssuerURL:         oidcSrv.issuer,
		ClientID:          testClientID,
		ClientSecret:      testClientSecret,
		RedirectURL:       "https://app.example.test/api/auth/callback",
		AllowedSubs:       []string{"different-sub"},
		SessionSlidingTTL: time.Hour,
		SessionMaxTTL:     2 * time.Hour,
		AuthRateLimit:     50,
		HTTPClient:        oidcSrv.httpClient(nil),
	}, store, logging.New(io.Discard), prometheus.NewRegistry())
	routerRevoked := newAuthTestRouter(svcRevoked)

	revokedClient := oidcSrv.httpClient(routerRevoked)
	revokedClient.Jar = jar
	meDenied, err := revokedClient.Get("https://app.example.test/api/me")
	require.NoError(t, err)
	_ = meDenied.Body.Close()
	assert.Equal(t, http.StatusForbidden, meDenied.StatusCode)
}

func TestService_RateLimitCountsOneClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		first  string
		second string
		shared bool
	}{
		{name: "same IPv6 /64", first: "2001:db8:1:2::1", second: "2001:db8:1:2:ffff::9", shared: true},
		{name: "other IPv6 /64", first: "2001:db8:1:2::1", second: "2001:db8:1:3::1"},
		{name: "IPv4-mapped address", first: "198.51.100.7", second: "::ffff:198.51.100.7", shared: true},
		{name: "other IPv4-mapped address", first: "::ffff:198.51.100.7", second: "::ffff:198.51.100.8"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc := auth.NewService(
				auth.Config{AuthRateLimit: 1}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry(),
			)
			router := newAuthTestRouter(svc)
			call := func(peer string) string {
				req := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
				req.RemoteAddr = net.JoinHostPort(peer, "44321")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				return rec.Header().Get("Location")
			}

			assert.NotEqual(t, "/login?error=rate_limited", call(tc.first))
			assert.Equal(t, tc.shared, call(tc.second) == "/login?error=rate_limited")
		})
	}
}

func TestService_LongestNextFitsItsCookie(t *testing.T) {
	t.Parallel()

	const maxCookieBytes = 4096
	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	svc := auth.NewService(auth.Config{
		IssuerURL:   oidcSrv.issuer,
		ClientID:    testClientID,
		RedirectURL: "https://app.example.test/api/auth/callback",
		HTTPClient:  oidcSrv.httpClient(nil),
	}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())
	next := "/?" + strings.Repeat("&", 1022)
	req := httptest.NewRequest(http.MethodGet, "/api/auth/login?next="+url.QueryEscape(next), nil)
	rec := httptest.NewRecorder()

	newAuthTestRouter(svc).ServeHTTP(rec, req)

	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Less(t, len(cookies[0].String()), maxCookieBytes)
}

func TestService_OpenRedirectControlCharsRejected(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		rawNext  string
		expected string
	}{
		{name: "encoded tab", rawNext: "/%09/evil.example", expected: "/"},
		{name: "protocol relative", rawNext: "//evil.example", expected: "/"},
		{name: "absolute url", rawNext: "https://evil.example/phish", expected: "/"},
		{name: "backslash second char", rawNext: "/\\evil.example", expected: "/"},
		{name: "percent-encoded backslash in path", rawNext: "/%255cevil.example", expected: "/"},
		{name: "crlf header injection", rawNext: "/%0d%0aSet-Cookie:%20x=1", expected: "/"},
		{name: "valid root with query", rawNext: "/?tab=1", expected: "/?tab=1"},
		{name: "valid relative path", rawNext: "/profiles", expected: "/profiles"},
		{name: "longest next", rawNext: "/" + strings.Repeat("a", 1023), expected: "/" + strings.Repeat("a", 1023)},
		{name: "too long", rawNext: "/" + strings.Repeat("a", 1024), expected: "/"},
		{name: "api", rawNext: "/api", expected: "/"},
		{name: "api route", rawNext: "/api/me", expected: "/"},
		{name: "api behind dot segments", rawNext: "/x/../api/me", expected: "/"},
		{name: "api behind encoded dot segments", rawNext: "/x/%252e%252e/api/me", expected: "/"},
		{name: "api before an empty segment", rawNext: "/api//../me", expected: "/"},
		{name: "login", rawNext: "/login", expected: "/"},
		{name: "login with query", rawNext: "/login%3Ferror%3Dauth_failed", expected: "/"},
		{name: "dot segment before another host", rawNext: "/.//evil.example", expected: "/"},
		{name: "encoded dot segment before another host", rawNext: "/%252E//evil.example", expected: "/"},
		{name: "dot segments above the root", rawNext: "/..//evil.example", expected: "/"},
		{name: "dot segments back to the root", rawNext: "/a/..//evil.example", expected: "/"},
		{name: "dot segments past an empty segment", rawNext: "/a//../..//evil.example", expected: "/"},
		{name: "encoded dot segments above the root", rawNext: "/%252e%252E//evil.example", expected: "/"},
		{name: "encoded dot segments back to the root", rawNext: "/a/%252E%252e//evil.example", expected: "/"},
		{name: "path which only starts like api", rawNext: "/apis", expected: "/apis"},
		{name: "encoded slash before api", rawNext: "/a%252Fb/../api/me", expected: "/"},
		{name: "encoded slash before login", rawNext: "/a%252Fb/../login%3Ferror=x", expected: "/"},
		{name: "encoded slash and dots", rawNext: "/a%252Fb/%252e%252e/api/auth/login", expected: "/"},
		{name: "encoded slashes below api", rawNext: "/api/x%252F..%252F..%252Fprofiles", expected: "/"},
		{name: "encoded slashes below flights", rawNext: "/api/flights/..%252F..%252F..", expected: "/"},
		{name: "encoded slashes below login", rawNext: "/login/..%252F..", expected: "/"},
		{name: "space and lower case slashes", rawNext: "/api/%20%252f..%252f..", expected: "/"},
		{name: "encoded slash in the query", rawNext: "/?from=%252Fapi", expected: "/?from=%2Fapi"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
			svc := auth.NewService(auth.Config{
				IssuerURL:         oidcSrv.issuer,
				ClientID:          testClientID,
				ClientSecret:      testClientSecret,
				RedirectURL:       "https://app.example.test/api/auth/callback",
				AllowedSubs:       []string{testAllowedSub},
				SessionSlidingTTL: time.Hour,
				SessionMaxTTL:     2 * time.Hour,
				AuthRateLimit:     50,
				HTTPClient:        oidcSrv.httpClient(nil),
			}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())
			router := newAuthTestRouter(svc)

			jar, err := cookiejar.New(nil)
			require.NoError(t, err)
			client := oidcSrv.httpClient(router)
			client.Jar = jar
			client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
				if req.URL.Host == "app.example.test" && !strings.HasPrefix(req.URL.Path, "/api/auth/") {
					return http.ErrUseLastResponse
				}
				return nil
			}

			resp, err := client.Get("https://app.example.test/api/auth/login?next=" + tc.rawNext)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusFound, resp.StatusCode)
			assert.Equal(t, tc.expected, resp.Header.Get("Location"))
		})
	}
}

func TestService_SessionTouchThrottleSlidingAndHardExpiry(t *testing.T) {
	t.Parallel()

	current := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return current }

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	store := newMemStore()
	store.now = clock

	slidingTTL := 30 * 24 * time.Hour
	maxTTL := 90 * 24 * time.Hour
	svc := auth.NewService(auth.Config{
		IssuerURL:         oidcSrv.issuer,
		ClientID:          testClientID,
		ClientSecret:      testClientSecret,
		RedirectURL:       "https://app.example.test/api/auth/callback",
		AllowedSubs:       []string{testAllowedSub},
		SessionSlidingTTL: slidingTTL,
		SessionMaxTTL:     maxTTL,
		AuthRateLimit:     50,
		HTTPClient:        oidcSrv.httpClient(nil),
		Now:               clock,
	}, store, logging.New(io.Discard), prometheus.NewRegistry())
	router := newAuthTestRouter(svc)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := oidcSrv.httpClient(router)
	client.Jar = jar
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if req.URL.Path == "/" {
			return http.ErrUseLastResponse
		}
		return nil
	}

	loginResp, err := client.Get("https://app.example.test/api/auth/login")
	require.NoError(t, err)
	_ = loginResp.Body.Close()

	var sessCookie *http.Cookie
	for _, ck := range loginResp.Cookies() {
		if ck.Name == auth.SessionCookieName {
			sessCookie = ck
		}
	}
	require.NotNil(t, sessCookie)
	assert.Equal(t, int(maxTTL.Seconds()), sessCookie.MaxAge)

	// within 5 minutes: TouchSession is throttled
	current = current.Add(2 * time.Minute)
	r1, err := client.Get("https://app.example.test/api/me")
	require.NoError(t, err)
	_ = r1.Body.Close()
	assert.Equal(t, http.StatusOK, r1.StatusCode)
	assert.Equal(t, 0, store.touched)

	// after 6 minutes: TouchSession updates expires_at
	current = current.Add(4 * time.Minute)
	r2, err := client.Get("https://app.example.test/api/me")
	require.NoError(t, err)
	_ = r2.Body.Close()
	assert.Equal(t, http.StatusOK, r2.StatusCode)
	assert.Equal(t, 1, store.touched)

	// slide across 25-day hops past initial 30-day window up to day 75
	for range 3 {
		current = current.Add(25 * 24 * time.Hour)
		rx, reqErr := client.Get("https://app.example.test/api/me")
		require.NoError(t, reqErr)
		_ = rx.Body.Close()
		assert.Equal(t, http.StatusOK, rx.StatusCode)
	}

	// past 90-day hard limit: session rejected even though sliding touched at day 75
	current = current.Add(16 * 24 * time.Hour)
	rExpired, err := client.Get("https://app.example.test/api/me")
	require.NoError(t, err)
	_ = rExpired.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, rExpired.StatusCode)
}

func TestService_EmptyRedirectURLFailsClosed(t *testing.T) {
	t.Parallel()

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	svc := auth.NewService(auth.Config{
		IssuerURL:     oidcSrv.issuer,
		ClientID:      testClientID,
		RedirectURL:   "",
		AllowedSubs:   []string{testAllowedSub},
		AuthRateLimit: 50,
		HTTPClient:    oidcSrv.httpClient(nil),
	}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())
	router := newAuthTestRouter(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/login?error=login_unavailable", rec.Header().Get("Location"))
}

func TestService_RateLimitHonorsTrustedProxyXFF(t *testing.T) {
	t.Parallel()

	oidcSrv := newFakeOIDCServer(t, testAllowedSub, true)
	svc := auth.NewService(auth.Config{
		IssuerURL:     oidcSrv.issuer,
		ClientID:      testClientID,
		ClientSecret:  testClientSecret,
		RedirectURL:   "https://app.example.test/api/auth/callback",
		AllowedSubs:   []string{testAllowedSub},
		AuthRateLimit: 2,
		HTTPClient:    oidcSrv.httpClient(nil),
	}, newMemStore(), logging.New(io.Discard), prometheus.NewRegistry())
	router := newAuthTestRouter(svc)

	// untrusted public peer IP: X-Forwarded-For spoofing must be ignored
	for i := range 2 {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
		req.RemoteAddr = "198.51.100.10:12345"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusFound, rec.Code)
	}
	spoofReq := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
	spoofReq.RemoteAddr = "198.51.100.10:12345"
	spoofReq.Header.Set("X-Forwarded-For", "203.0.113.99")
	spoofRec := httptest.NewRecorder()
	router.ServeHTTP(spoofRec, spoofReq)
	assert.Equal(t, http.StatusFound, spoofRec.Code)
	assert.Equal(t, "/login?error=rate_limited", spoofRec.Header().Get("Location"))
	assert.Equal(t, "60", spoofRec.Header().Get("Retry-After"))

	// the callback is followed by the browser as a page too, the other routes keep their JSON
	callbackReq := httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil)
	callbackReq.RemoteAddr = "198.51.100.10:12345"
	callbackRec := httptest.NewRecorder()
	router.ServeHTTP(callbackRec, callbackReq)
	assert.Equal(t, http.StatusFound, callbackRec.Code)
	assert.Equal(t, "/login?error=rate_limited", callbackRec.Header().Get("Location"))
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logoutReq.RemoteAddr = "198.51.100.10:12345"
	logoutRec := httptest.NewRecorder()
	router.ServeHTTP(logoutRec, logoutReq)
	assert.Equal(t, http.StatusTooManyRequests, logoutRec.Code)
	assert.JSONEq(
		t,
		`{"message":"Too Many Requests","code":"`+string(api.ErrorCodeRateLimited)+`"}`,
		logoutRec.Body.String(),
	)

	// private-network proxy peer: distinct X-Forwarded-For clients get separate buckets
	for i := range 2 {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
		req.RemoteAddr = "10.0.0.5:44321"
		req.Header.Set("X-Forwarded-For", "203.0.113.50")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusFound, rec.Code, "proxy client A attempt %d", i+1)
	}
	reqABlocked := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
	reqABlocked.RemoteAddr = "10.0.0.5:44321"
	reqABlocked.Header.Set("X-Forwarded-For", "203.0.113.50")
	recABlocked := httptest.NewRecorder()
	router.ServeHTTP(recABlocked, reqABlocked)
	assert.Equal(t, "/login?error=rate_limited", recABlocked.Header().Get("Location"))

	reqBAllowed := httptest.NewRequest(http.MethodGet, "/api/auth/login", nil)
	reqBAllowed.RemoteAddr = "10.0.0.5:44321"
	reqBAllowed.Header.Set("X-Forwarded-For", "203.0.113.51")
	recBAllowed := httptest.NewRecorder()
	router.ServeHTTP(recBAllowed, reqBAllowed)
	assert.Equal(t, http.StatusFound, recBAllowed.Code)
}

func TestOIDC_DexEndToEnd(t *testing.T) {
	isCI := os.Getenv("CI") == "true"
	if !isCI && os.Getenv("OIDC_TEST_DEX") != "1" {
		t.Skip("set OIDC_TEST_DEX=1 with Dex and PostgreSQL running to execute TestOIDC_DexEndToEnd")
	}

	issuerURL := os.Getenv("OIDC_ISSUER_URL")
	if issuerURL == "" {
		issuerURL = "http://127.0.0.1:5556/dex"
	}
	clientID := os.Getenv("OIDC_CLIENT_ID")
	if clientID == "" {
		clientID = "flight-briefing-local"
	}
	clientSecret := os.Getenv("OIDC_CLIENT_SECRET")
	if clientSecret == "" {
		clientSecret = "local-dev-secret-not-for-prod"
	}
	redirectURL := os.Getenv("OIDC_REDIRECT_URL")
	if redirectURL == "" {
		redirectURL = "http://127.0.0.1:8080/api/auth/callback"
	}
	allowedSub := os.Getenv("OIDC_ALLOWED_SUBS")
	if allowedSub == "" {
		allowedSub = dexExpectedSub
	}

	ownerURL := os.Getenv("DB_OWNER_URL")
	appURL := os.Getenv("DB_APP_URL")
	require.NotEmpty(t, ownerURL, "DB_OWNER_URL must be set for Dex end-to-end test")
	require.NotEmpty(t, appURL, "DB_APP_URL must be set for Dex end-to-end test")
	require.NoError(t, db.ValidateTestDatabaseURL(ownerURL))
	require.NoError(t, db.ValidateTestDatabaseURL(appURL))

	ctx := context.Background()
	ownerPool, err := db.OpenPool(ctx, ownerURL)
	require.NoError(t, err)
	t.Cleanup(ownerPool.Close)
	require.NoError(t, db.Ping(ctx, ownerPool))

	_, err = ownerPool.Exec(ctx, `
		DROP SCHEMA IF EXISTS app CASCADE;
		DROP SCHEMA IF EXISTS reference CASCADE;
		DROP TABLE IF EXISTS public.goose_db_version;
	`)
	require.NoError(t, err)
	require.NoError(t, db.Migrate(ctx, ownerURL, logging.New(io.Discard)))
	_, err = db.LoadSeedFile(
		ctx,
		ownerURL,
		filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"),
		db.SeedOptions{},
	)
	require.NoError(t, err)

	appPool, err := db.OpenPool(ctx, appURL)
	require.NoError(t, err)
	t.Cleanup(appPool.Close)
	require.NoError(t, db.Ping(ctx, appPool))

	parsedRedirect, err := url.Parse(redirectURL)
	require.NoError(t, err)

	svc := auth.NewService(auth.Config{
		IssuerURL:         issuerURL,
		ClientID:          clientID,
		ClientSecret:      clientSecret,
		RedirectURL:       redirectURL,
		AllowedSubs:       strings.Split(allowedSub, ","),
		CookieSecure:      false,
		SessionSlidingTTL: time.Hour,
		SessionMaxTTL:     2 * time.Hour,
		AuthRateLimit:     50,
	}, auth.NewPGStore(appPool).WithRules(rules.MustLoad()), logging.New(io.Discard), prometheus.NewRegistry())

	router := newAuthTestRouter(svc)
	router.GET("/", func(c *echo.Context) error {
		return c.String(http.StatusOK, "home")
	})

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", parsedRedirect.Host)
	require.NoError(t, err)
	ts := httptest.NewUnstartedServer(router)
	ts.Listener = listener
	ts.Start()
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	httpClient := &http.Client{
		Jar:     jar,
		Timeout: 10 * time.Second,
	}

	// step 1: start login so Dex renders the HTML password login form
	loginResp, err := httpClient.Get(ts.URL + "/api/auth/login")
	require.NoError(t, err, "Dex must be reachable when OIDC_TEST_DEX=1")

	// step 2: submit local dev credentials (and approval form if shown) to complete callback and redirect to /
	cbResp, cbBody := submitDexLogin(t, httpClient, loginResp)
	require.Equal(t, http.StatusOK, cbResp.StatusCode, "callback flow failed: %s", string(cbBody))
	assert.Equal(t, "home", string(cbBody))

	// step 3: verify session cookie works on /api/me
	meResp, err := httpClient.Get(ts.URL + "/api/me")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, meResp.StatusCode)
	var me map[string]string
	require.NoError(t, json.NewDecoder(meResp.Body).Decode(&me))
	_ = meResp.Body.Close()
	assert.Equal(t, testPilotEmail, me["email"])
	require.NotEmpty(t, me["user_id"])

	// step 4: verify DB user sub matches Dex deterministic sub and the user reads the 6 synthetic default station pins
	userID, err := uuid.Parse(me["user_id"])
	require.NoError(t, err)
	q := sqlc.New(appPool)
	var sub string
	require.NoError(t, appPool.QueryRow(ctx, `SELECT oidc_sub FROM app.app_user WHERE id = $1`, userID).Scan(&sub))
	assert.Equal(t, dexExpectedSub, sub, "unexpected Dex sub")

	pins, err := q.ListStationPins(ctx, sqlc.ListStationPinsParams{UserID: userID})
	require.NoError(t, err)
	assert.Len(t, pins, 6)
}

func submitDexLogin(t *testing.T, client *http.Client, loginResp *http.Response) (*http.Response, []byte) {
	t.Helper()

	formBytes, err := io.ReadAll(loginResp.Body)
	_ = loginResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, loginResp.StatusCode, "expected Dex login form page")

	postURL, found, err := extractFormAction(loginResp.Request.URL, formBytes)
	require.NoError(t, err)
	require.True(t, found, "failed to find login form action in Dex HTML")

	formValues := extractHiddenInputs(formBytes)
	formValues.Set("login", testPilotEmail)
	formValues.Set("password", "pilot-local-dev")

	cbResp, err := client.PostForm(postURL.String(), formValues)
	require.NoError(t, err)
	cbBody, err := io.ReadAll(cbResp.Body)
	_ = cbResp.Body.Close()
	require.NoError(t, err)

	if cbResp.StatusCode != http.StatusOK || !strings.Contains(cbResp.Request.URL.Path, "/approval") {
		return cbResp, cbBody
	}

	approveURL, _, err := extractFormAction(cbResp.Request.URL, cbBody)
	require.NoError(t, err)

	approveValues := extractHiddenInputs(cbBody)
	for _, key := range []string{"req", "hmac"} {
		if approveValues.Get(key) == "" {
			if qVal := cbResp.Request.URL.Query().Get(key); qVal != "" {
				approveValues.Set(key, qVal)
			}
		}
	}
	approveValues.Set("approval", "approve")

	approveResp, err := client.PostForm(approveURL.String(), approveValues)
	require.NoError(t, err)
	approveBody, err := io.ReadAll(approveResp.Body)
	_ = approveResp.Body.Close()
	require.NoError(t, err)
	return approveResp, approveBody
}

func extractFormAction(baseURL *url.URL, pageHTML []byte) (*url.URL, bool, error) {
	actionRe := regexp.MustCompile(`(?i)<form[^>]+action="([^"]+)"`)
	matches := actionRe.FindSubmatch(pageHTML)
	if len(matches) <= 1 {
		return baseURL, false, nil
	}
	unescaped := html.UnescapeString(string(matches[1]))
	parsed, err := baseURL.Parse(unescaped)
	if err != nil {
		return nil, false, err
	}
	return parsed, true, nil
}

func extractHiddenInputs(pageHTML []byte) url.Values {
	values := url.Values{}
	inputTagRe := regexp.MustCompile(`(?i)<input\b[^>]*>`)
	attrRe := regexp.MustCompile(`(?i)\b(type|name|value)\s*=\s*"([^"]*)"`)
	for _, tag := range inputTagRe.FindAll(pageHTML, -1) {
		var inputType, name, val string
		for _, m := range attrRe.FindAllSubmatch(tag, -1) {
			switch strings.ToLower(string(m[1])) {
			case "type":
				inputType = strings.ToLower(string(m[2]))
			case "name":
				name = html.UnescapeString(string(m[2]))
			case "value":
				val = html.UnescapeString(string(m[2]))
			}
		}
		if inputType == "hidden" && name != "" && values.Get(name) == "" {
			values.Set(name, val)
		}
	}
	return values
}
