package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

type errorResponse struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

type oidcTransaction struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"x,omitempty"`
}

type discoveredOIDC struct {
	provider  *oidc.Provider
	verifier  *oidc.IDTokenVerifier
	oauth2Cfg oauth2.Config
}

type idTokenClaims struct {
	Email string `json:"email"`
}

// Config configures generic OIDC PKCE login, session cookies, CSRF protection and auth rate limiting.
type Config struct {
	// IssuerURL is the OIDC discovery issuer URL.
	IssuerURL string
	// ClientID is the OIDC client identifier.
	ClientID string
	// ClientSecret is the OIDC client secret.
	ClientSecret string
	// RedirectURL is the OIDC callback URL.
	RedirectURL string
	// AllowedSubs is the allow-list of OIDC sub values permitted to establish and use sessions.
	AllowedSubs []string
	// CookieSecure sets the Secure flag on auth and session cookies.
	CookieSecure bool
	// SessionSlidingTTL is the sliding session lifetime, defaults to 720h.
	SessionSlidingTTL time.Duration
	// SessionMaxTTL is the hard maximum session lifetime, defaults to 2160h.
	SessionMaxTTL time.Duration
	// AuthRateLimit is the maximum /api/auth requests per minute per client (IPv4 address or IPv6 /64), defaults to 20.
	AuthRateLimit int
	// HTTPClient is an optional client for OIDC discovery and token exchange; defaults to a 10s timeout.
	HTTPClient *http.Client
	// Now is an optional clock function; defaults to time.Now.
	Now func() time.Time
}

// Service implements generic OIDC PKCE authentication, server-side sessions, CSRF protection and auth rate limiting.
type Service struct {
	cfg           Config
	allowedSubs   map[string]struct{}
	store         Store
	logger        *slog.Logger
	httpClient    *http.Client
	metrics       *Metrics
	rateLimitMW   echo.MiddlewareFunc
	now           func() time.Time
	mu            sync.RWMutex
	discovered    *discoveredOIDC
	discoverGroup singleflight.Group
}

// NewService constructs an authentication service without contacting the OIDC provider at startup.
// cfg: The OIDC, cookie, session and rate-limit configuration.
// store: The persistence store for users and sessions.
// logger: The structured logger for auth events.
// registerer: Optional Prometheus registerer for auth metrics.
func NewService(cfg Config, store Store, logger *slog.Logger, registerer prometheus.Registerer) *Service {
	if cfg.SessionSlidingTTL <= 0 {
		cfg.SessionSlidingTTL = defaultSlidingTTL
	}
	if cfg.SessionMaxTTL <= 0 {
		cfg.SessionMaxTTL = defaultMaxTTL
	}
	if cfg.SessionSlidingTTL > cfg.SessionMaxTTL {
		cfg.SessionSlidingTTL = cfg.SessionMaxTTL
	}
	if cfg.AuthRateLimit <= 0 {
		cfg.AuthRateLimit = defaultRateLimit
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: oidcHTTPTimeout}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	allowed := make(map[string]struct{}, len(cfg.AllowedSubs))
	for _, sub := range cfg.AllowedSubs {
		trimmed := strings.TrimSpace(sub)
		if trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	metrics := NewMetrics(registerer)
	svc := &Service{
		cfg:         cfg,
		allowedSubs: allowed,
		store:       store,
		logger:      logger,
		httpClient:  httpClient,
		metrics:     metrics,
		now:         nowFn,
	}
	svc.rateLimitMW = svc.buildRateLimitMiddleware()
	return svc
}

func (s *Service) buildRateLimitMiddleware() echo.MiddlewareFunc {
	perSecond := rate.Limit(s.cfg.AuthRateLimit) / secondsPerMinute
	store := middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
		Rate:      float64(perSecond),
		Burst:     s.cfg.AuthRateLimit,
		ExpiresIn: rateLimiterExpiresIn,
	})
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Store: store,
		IdentifierExtractor: func(c *echo.Context) (string, error) {
			return rateLimitKey(c.RealIP()), nil
		},
		ErrorHandler: func(c *echo.Context, _ error) error {
			return writeRateLimited(c)
		},
		DenyHandler: func(c *echo.Context, _ string, _ error) error {
			s.metrics.recordRateLimitRejection()
			c.Response().Header().Set("Retry-After", retryAfterSeconds)
			return writeRateLimited(c)
		},
	})
}

// rateLimitKey counts an IPv6 /64 network as one client, as one user has many addresses of it.
func rateLimitKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if !addr.Is6() {
		return addr.String()
	}
	network, err := addr.Prefix(clientPrefixBits)
	if err != nil {
		return ip
	}
	return network.String()
}

// RateLimitMiddleware returns the Echo middleware applying rate limiting per client (IPv4 address or IPv6 /64) to
// /api/auth/* routes.
func (s *Service) RateLimitMiddleware() echo.MiddlewareFunc {
	return s.rateLimitMW
}

// RequireSession validates fb_session, enforces OIDC_ALLOWED_SUBS, slides expires_at and attaches Session to context.
func (s *Service) RequireSession() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			sess, status := s.authenticateRequest(c)
			if status != http.StatusOK {
				if status == http.StatusForbidden {
					return writeCodedError(c, status, codeAccountNotAllowed)
				}
				return writeStatusError(c, status)
			}
			ctx := WithSession(c.Request().Context(), sess)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}

// RequireCSRF returns an Echo middleware requiring a matching X-CSRF-Token header on mutating methods.
func (s *Service) RequireCSRF() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if !isMutatingMethod(c.Request().Method) {
				return next(c)
			}
			ctx := c.Request().Context()
			sess, ok := SessionFromContext(ctx)
			if !ok {
				return writeStatusError(c, http.StatusUnauthorized)
			}
			provided := c.Request().Header.Get(CSRFHeaderName)
			if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(sess.CSRFToken)) != 1 {
				s.metrics.recordCSRFRejection()
				s.logger.WarnContext(ctx, "csrf validation failed",
					slog.String(logging.KeyReason, "csrf_token_mismatch"),
					slog.String(logging.KeyUserID, sess.UserID.String()))
				return writeCodedError(c, http.StatusForbidden, codeCSRFRejected)
			}
			return next(c)
		}
	}
}

// HandleLogin starts the generic OIDC PKCE authorization code flow and redirects to the provider. A browser
// follows it, so a failure leads back to the login page.
// c: The Echo request context.
// nextPath: Optional relative path to redirect to after callback completes.
func (s *Service) HandleLogin(c *echo.Context, nextPath *string) error {
	setNoStore(c)
	ctx := c.Request().Context()
	disc, err := s.discover(ctx)
	if err != nil {
		s.metrics.recordOIDCEvent(eventDiscoveryFailed)
		s.logger.ErrorContext(ctx, "oidc discovery failed", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, loginErrUnavailable)
	}

	state, err := randomToken()
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to generate oidc state", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, loginErrUnavailable)
	}
	nonce, err := randomToken()
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to generate oidc nonce", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, loginErrUnavailable)
	}
	verifier := oauth2.GenerateVerifier()

	rawNext := rootCookiePath
	if nextPath != nil {
		rawNext = sanitizeNext(*nextPath)
	}
	txCookieVal, err := encodeTransaction(oidcTransaction{
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		Next:     rawNext,
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to encode oidc transaction", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, loginErrUnavailable)
	}

	c.SetCookie(s.newCookie(TransactionCookieName, txCookieVal, authCookiePath, txCookieMaxAge))

	authURL := disc.oauth2Cfg.AuthCodeURL(
		state,
		oidc.Nonce(nonce),
		oauth2.S256ChallengeOption(verifier),
	)
	s.metrics.recordOIDCEvent(eventLoginStarted)
	return c.Redirect(http.StatusFound, authURL)
}

// HandleCallback validates state, exchanges the code with PKCE, verifies the ID token and creates a session.
// c: The Echo request context.
func (s *Service) HandleCallback(c *echo.Context) error {
	setNoStore(c)
	ctx := c.Request().Context()
	s.clearTransactionCookie(c)

	if oidcErr := c.QueryParam("error"); oidcErr != "" {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc provider returned an error", slog.String(logging.KeyReason, oidcErr))
		if oidcErr == callbackErrAccessDenied {
			return redirectLoginError(c, callbackErrAccessDenied)
		}
		return redirectLoginError(c, callbackErrAuthFailed)
	}

	tx, ok := readTransactionCookie(c)
	if !ok {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(
			ctx,
			"missing or invalid oidc transaction cookie",
			slog.String(logging.KeyReason, "missing_tx_cookie"),
		)
		return redirectLoginError(c, callbackErrInvalidState)
	}

	code := c.QueryParam("code")
	state := c.QueryParam("state")
	if code == "" || state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(tx.State)) != 1 {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc callback state validation failed",
			slog.String(logging.KeyReason, "state_mismatch"))
		return redirectLoginError(c, callbackErrInvalidState)
	}

	disc, err := s.discover(ctx)
	if err != nil {
		s.metrics.recordOIDCEvent(eventDiscoveryFailed)
		s.logger.ErrorContext(ctx, "oidc discovery failed on callback", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, callbackErrAuthFailed)
	}

	sub, email, errCode, verifyErr := s.exchangeAndVerify(ctx, disc, code, tx)
	if verifyErr != nil {
		return redirectLoginError(c, errCode)
	}

	return s.establishSession(c, sub, email, sanitizeNext(tx.Next))
}

// storeErrorCode tells a login which can be tried again, as the database did not answer in time, from a failed one.
func storeErrorCode(err error) string {
	if db.IsTxLimit(err) {
		return loginErrUnavailable
	}
	return callbackErrAuthFailed
}

// HandleLogout revokes the active server-side session and clears the session cookie.
// c: The Echo request context.
func (s *Service) HandleLogout(c *echo.Context) error {
	setNoStore(c)
	ctx := c.Request().Context()
	sess, ok := SessionFromContext(ctx)
	if !ok {
		return writeStatusError(c, http.StatusUnauthorized)
	}
	if err := s.store.RevokeSession(ctx, sess.ID, sess.UserID); err != nil {
		s.logger.ErrorContext(ctx, "failed to revoke session", slog.Any(logging.KeyError, err))
		status := http.StatusInternalServerError
		if db.IsTxLimit(err) {
			status = http.StatusServiceUnavailable
		}
		return writeStatusError(c, status)
	}
	s.clearSessionCookie(c)
	s.metrics.recordOIDCEvent(eventLogoutOK)
	return c.NoContent(http.StatusNoContent)
}

func (s *Service) exchangeAndVerify(
	ctx context.Context,
	disc *discoveredOIDC,
	code string,
	tx oidcTransaction,
) (string, string, string, error) {
	oidcCtx := oidc.ClientContext(ctx, s.httpClient)
	token, err := disc.oauth2Cfg.Exchange(oidcCtx, code, oauth2.VerifierOption(tx.Verifier))
	if err != nil {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc token exchange failed", slog.Any(logging.KeyError, err))
		return "", "", callbackErrAuthFailed, fmt.Errorf("failed to exchange oidc code: %w", err)
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc token response missing id_token",
			slog.String(logging.KeyReason, "missing_id_token"))
		return "", "", callbackErrAuthFailed, errors.New("missing id_token")
	}

	idToken, err := disc.verifier.Verify(oidcCtx, rawIDToken)
	if err != nil {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc id_token verification failed", slog.Any(logging.KeyError, err))
		return "", "", callbackErrAuthFailed, fmt.Errorf("failed to verify oidc id token: %w", err)
	}

	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(tx.Nonce)) != 1 {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc nonce verification failed", slog.String(logging.KeyReason, "nonce_mismatch"))
		return "", "", callbackErrInvalidState, errors.New("nonce mismatch")
	}

	var claims idTokenClaims
	if claimErr := idToken.Claims(&claims); claimErr != nil {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "failed to decode oidc id_token claims", slog.Any(logging.KeyError, claimErr))
		return "", "", callbackErrAuthFailed, fmt.Errorf("failed to decode oidc id token claims: %w", claimErr)
	}
	email := strings.TrimSpace(claims.Email)
	if email == "" {
		s.metrics.recordOIDCEvent(eventCallbackFailed)
		s.logger.WarnContext(ctx, "oidc id_token missing email claim",
			slog.String(logging.KeyReason, "email_missing"))
		return "", "", callbackErrAuthFailed, ErrEmailMissing
	}

	if !s.isAllowedSub(idToken.Subject) {
		s.metrics.recordOIDCEvent(eventSubForbidden)
		s.logger.WarnContext(ctx, "oidc subject is not in allowed list",
			slog.String(logging.KeyReason, "sub_not_allowed"),
			slog.String(logging.KeyOIDCSub, idToken.Subject))
		return "", "", callbackErrNotAllowed, errors.New("subject not allowed")
	}

	return idToken.Subject, email, "", nil
}

func (s *Service) establishSession(c *echo.Context, sub string, email string, redirectTarget string) error {
	ctx := c.Request().Context()
	user, err := s.store.UpsertUserAndBootstrap(ctx, sub, email)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to upsert user on callback", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, storeErrorCode(err))
	}

	rawSessionToken, err := randomToken()
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to generate session token", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, callbackErrAuthFailed)
	}
	csrfToken, err := randomToken()
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to generate csrf token", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, callbackErrAuthFailed)
	}

	now := s.now().UTC()
	if _, err = s.store.CreateSession(ctx, CreateSessionInput{
		UserID:        user.ID,
		TokenHash:     hashToken(rawSessionToken),
		CSRFToken:     csrfToken,
		ExpiresAt:     now.Add(s.cfg.SessionSlidingTTL),
		HardExpiresAt: now.Add(s.cfg.SessionMaxTTL),
	}); err != nil {
		s.logger.ErrorContext(ctx, "failed to store session", slog.Any(logging.KeyError, err))
		return redirectLoginError(c, storeErrorCode(err))
	}

	// cookie MaxAge uses the hard TTL so browsers keep the cookie while server-side sliding extends expires_at
	c.SetCookie(s.newCookie(
		SessionCookieName,
		rawSessionToken,
		rootCookiePath,
		int(s.cfg.SessionMaxTTL.Seconds()),
	))

	s.metrics.recordOIDCEvent(eventCallbackOK)
	s.logger.InfoContext(ctx, "oidc login completed",
		slog.String(logging.KeyEvent, "login_ok"),
		slog.String(logging.KeyUserID, user.ID.String()))
	return c.Redirect(http.StatusFound, redirectTarget)
}

func (s *Service) discover(ctx context.Context) (*discoveredOIDC, error) {
	s.mu.RLock()
	cached := s.discovered
	s.mu.RUnlock()
	if cached != nil {
		return cached, nil
	}

	if strings.TrimSpace(s.cfg.IssuerURL) == "" ||
		strings.TrimSpace(s.cfg.ClientID) == "" ||
		strings.TrimSpace(s.cfg.RedirectURL) == "" {
		return nil, ErrOIDCNotConfigured
	}

	val, err, _ := s.discoverGroup.Do("discover", func() (any, error) {
		s.mu.RLock()
		existing := s.discovered
		s.mu.RUnlock()
		if existing != nil {
			return existing, nil
		}

		// detach caller cancellation so one aborted request cannot fail discovery for concurrent waiters
		discCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oidcHTTPTimeout)
		defer cancel()
		oidcCtx := oidc.ClientContext(discCtx, s.httpClient)

		provider, discErr := oidc.NewProvider(oidcCtx, s.cfg.IssuerURL)
		if discErr != nil {
			return nil, fmt.Errorf("failed to discover oidc issuer %q: %w", s.cfg.IssuerURL, discErr)
		}

		res := &discoveredOIDC{
			provider: provider,
			verifier: provider.Verifier(&oidc.Config{ClientID: s.cfg.ClientID}),
			oauth2Cfg: oauth2.Config{
				ClientID:     s.cfg.ClientID,
				ClientSecret: s.cfg.ClientSecret,
				RedirectURL:  s.cfg.RedirectURL,
				Endpoint:     provider.Endpoint(),
				Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
			},
		}

		s.mu.Lock()
		s.discovered = res
		s.mu.Unlock()
		return res, nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to initialize oidc provider: %w", err)
	}
	disc, ok := val.(*discoveredOIDC)
	if !ok {
		return nil, ErrOIDCNotConfigured
	}
	return disc, nil
}

func (s *Service) authenticateRequest(c *echo.Context) (Session, int) {
	cookie, err := c.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		s.metrics.recordSessionRejection("missing")
		return Session{}, http.StatusUnauthorized
	}

	ctx := c.Request().Context()
	sess, err := s.store.GetActiveSession(ctx, hashToken(cookie.Value))
	if err != nil {
		return Session{}, s.sessionLookupStatus(ctx, err)
	}

	now := s.now().UTC()
	if !now.Before(sess.ExpiresAt) || !now.Before(sess.HardExpiresAt) {
		s.metrics.recordSessionRejection("invalid")
		return Session{}, http.StatusUnauthorized
	}

	if !s.isAllowedSub(sess.OIDCSub) {
		s.metrics.recordSessionRejection("sub_not_allowed")
		s.logger.WarnContext(ctx, "authenticated session subject is no longer in allowed list",
			slog.String(logging.KeyReason, "sub_not_allowed"),
			slog.String(logging.KeyUserID, sess.UserID.String()))
		return Session{}, http.StatusForbidden
	}

	s.slideSession(ctx, &sess, now)
	return sess, http.StatusOK
}

func (s *Service) isAllowedSub(sub string) bool {
	_, ok := s.allowedSubs[sub]
	return ok
}

func (s *Service) sessionLookupStatus(ctx context.Context, err error) int {
	if errors.Is(err, ErrSessionNotFound) {
		s.metrics.recordSessionRejection("invalid")
		return http.StatusUnauthorized
	}
	s.logger.ErrorContext(ctx, "session lookup failed", slog.Any(logging.KeyError, err))
	if errors.Is(err, ErrDatabaseUnavailable) || db.IsTxLimit(err) {
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

func (s *Service) slideSession(ctx context.Context, sess *Session, now time.Time) {
	// throttle session touches to at most once every 5 minutes to avoid a DB write on every request
	if !sess.LastSeenAt.IsZero() && now.Sub(sess.LastSeenAt) < sessionTouchInterval {
		return
	}
	newExpires := now.Add(s.cfg.SessionSlidingTTL)
	if newExpires.After(sess.HardExpiresAt) {
		newExpires = sess.HardExpiresAt
	}
	if err := s.store.TouchSession(ctx, sess.ID, sess.UserID, newExpires); err != nil {
		s.logger.WarnContext(ctx, "failed to slide session expiration", slog.Any(logging.KeyError, err))
		return
	}
	sess.ExpiresAt = newExpires
	sess.LastSeenAt = now
}

func (s *Service) newCookie(name string, value string, path string, maxAge int) *http.Cookie {
	//nolint:gosec // cookie Secure flag defaults to true and is only disabled for local HTTP dev
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

func (s *Service) clearTransactionCookie(c *echo.Context) {
	c.SetCookie(s.newCookie(TransactionCookieName, "", authCookiePath, -1))
}

func (s *Service) clearSessionCookie(c *echo.Context) {
	c.SetCookie(s.newCookie(SessionCookieName, "", rootCookiePath, -1))
}

func setNoStore(c *echo.Context) {
	c.Response().Header().Set("Cache-Control", "no-store")
}

func redirectLoginError(c *echo.Context, code string) error {
	return c.Redirect(http.StatusFound, loginErrorPrefix+code)
}

func writeStatusError(c *echo.Context, status int) error {
	return writeCodedError(c, status, "")
}

func writeCodedError(c *echo.Context, status int, code string) error {
	return c.JSON(status, errorResponse{Message: http.StatusText(status), Code: code})
}

func writeRateLimited(c *echo.Context) error {
	// the browser follows these two as pages
	if c.Path() == loginPath || c.Path() == callbackPath {
		return redirectLoginError(c, codeRateLimited)
	}
	return writeCodedError(c, http.StatusTooManyRequests, codeRateLimited)
}

func randomToken() (string, error) {
	buf := make([]byte, tokenByteLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func encodeTransaction(tx oidcTransaction) (string, error) {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	// HTML escaping writes six bytes for each "&" of next, which can push the cookie over the 4096 bytes of a browser
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(tx); err != nil {
		return "", fmt.Errorf("failed to marshal transaction: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(bytes.TrimSuffix(raw.Bytes(), []byte("\n"))), nil
}

func readTransactionCookie(c *echo.Context) (oidcTransaction, bool) {
	cookie, err := c.Cookie(TransactionCookieName)
	if err != nil || cookie.Value == "" {
		return oidcTransaction{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return oidcTransaction{}, false
	}
	var tx oidcTransaction
	if err = json.Unmarshal(raw, &tx); err != nil {
		return oidcTransaction{}, false
	}
	if tx.State == "" || tx.Nonce == "" || tx.Verifier == "" {
		return oidcTransaction{}, false
	}
	return tx, true
}

func sanitizeNext(next string) string {
	if len(next) > maxNextBytes {
		return rootCookiePath
	}
	for _, r := range next {
		if r < 0x20 || r == 0x7f {
			return rootCookiePath
		}
	}
	trimmed := strings.TrimSpace(next)
	if len(trimmed) == 0 || trimmed[0] != '/' {
		return rootCookiePath
	}
	if len(trimmed) > 1 && (trimmed[1] == '/' || trimmed[1] == '\\') {
		return rootCookiePath
	}
	if hasHiddenSlash(trimmed) {
		return rootCookiePath
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Opaque != "" || parsed.User != nil {
		return rootCookiePath
	}
	target := parsed.Path
	if len(target) == 0 || target[0] != '/' {
		return rootCookiePath
	}
	if len(target) > 1 && (target[1] == '/' || target[1] == '\\') {
		return rootCookiePath
	}
	if strings.Contains(target, "\\") {
		return rootCookiePath
	}
	if isReservedPath(target) {
		return rootCookiePath
	}
	return trimmed
}

// hasHiddenSlash reports whether next has a backslash, which a browser reads as a slash, or a "%2F" in its path.
// Decoded, the latter splits a segment which a browser keeps whole, and the check of the reserved paths would see
// another path.
func hasHiddenSlash(next string) bool {
	if strings.Contains(next, "\\") {
		return true
	}
	if end := strings.IndexAny(next, "?#"); end >= 0 {
		next = next[:end]
	}
	return strings.Contains(strings.ToLower(next), "%2f")
}

// isReservedPath reports whether a sign-in must not lead to the path: the API, the login page and another host.
func isReservedPath(target string) bool {
	// a browser keeps empty segments when it resolves "..", path.Clean drops them first, so both results count
	resolved := resolveAsBrowser(target)
	// a path which starts with "//" names another host
	if strings.HasPrefix(resolved, "//") {
		return true
	}
	for _, candidate := range []string{path.Clean(target), resolved} {
		for _, reserved := range []string{apiPath, loginPagePath} {
			if candidate == reserved || strings.HasPrefix(candidate, reserved+"/") {
				return true
			}
		}
	}
	return false
}

// resolveAsBrowser resolves the dot segments of a path which starts with "/" as the URL standard of browsers does:
// an empty segment counts like any other, so the result can start with "//".
func resolveAsBrowser(target string) string {
	segments := strings.Split(target[1:], "/")
	var resolved []string
	for i, segment := range segments {
		if segment != "." && segment != ".." {
			resolved = append(resolved, segment)
			continue
		}
		if segment == ".." && len(resolved) > 0 {
			resolved = resolved[:len(resolved)-1]
		}
		// a path which ends in a dot segment keeps its trailing slash
		if i == len(segments)-1 {
			resolved = append(resolved, "")
		}
	}
	return rootCookiePath + strings.Join(resolved, "/")
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}
