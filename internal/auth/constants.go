package auth

import "time"

const (
	// SessionCookieName is the HttpOnly cookie carrying the opaque session token.
	SessionCookieName = "fb_session"
	// TransactionCookieName is the short-lived HttpOnly cookie carrying OIDC PKCE state and nonce.
	TransactionCookieName = "fb_oidc_tx"
	// CSRFHeaderName is the HTTP header carrying the session's CSRF token on mutating requests.
	CSRFHeaderName = "X-Csrf-Token"

	authCookiePath   = "/api/auth"
	rootCookiePath   = "/"
	apiPath          = "/api"
	loginPagePath    = "/login"
	loginErrorPrefix = loginPagePath + "?error="
	loginPath        = "/api/auth/login"
	callbackPath     = "/api/auth/callback"
	txCookieMaxAge   = 300 // seconds
	tokenByteLength  = 32
	maxNextBytes     = 1024
	clientPrefixBits = 64 // the part of an IPv6 address which names the network of a user
	oidcHTTPTimeout  = 10 * time.Second

	defaultSlidingTTL    = 720 * time.Hour
	defaultMaxTTL        = 2160 * time.Hour
	defaultRateLimit     = 20
	secondsPerMinute     = 60.0
	retryAfterSeconds    = "60"
	rateLimiterExpiresIn = 5 * time.Minute
	sessionTouchInterval = 5 * time.Minute

	callbackErrAccessDenied = "access_denied"
	callbackErrNotAllowed   = "account_not_allowed"
	callbackErrInvalidState = "invalid_state"
	callbackErrAuthFailed   = "auth_failed"
	loginErrUnavailable     = "login_unavailable"

	// values of api.ErrorCode, repeated because api imports this package.
	codeRateLimited       = "rate_limited"
	codeCSRFRejected      = "csrf_rejected"
	codeAccountNotAllowed = "account_not_allowed"

	eventLoginStarted    = "login_started"
	eventCallbackOK      = "callback_ok"
	eventCallbackFailed  = "callback_failed"
	eventDiscoveryFailed = "discovery_failed"
	eventSubForbidden    = "sub_forbidden"
	eventLogoutOK        = "logout_ok"
)
