# 4. Generic OIDC PKCE and Server-Side Sessions

Accepted, 2026-12-19

## Context

The frontend and backend sit behind one origin where `/api` routes to the backend. The service needs standards-based authentication without coupling to a specific identity provider, must start cleanly even when the identity provider is temporarily unreachable and must protect browser sessions against token theft and cross-site request forgery.

## Decision

Authentication uses generic OpenID Connect (OIDC) authorization code flow with PKCE S256 via [go-oidc](https://github.com/coreos/go-oidc) v3 and `golang.org/x/oauth2` under `/api/auth/login`, `/api/auth/callback` and `/api/auth/logout`. OIDC discovery runs lazily on the first login or callback request behind a `singleflight` guard (detached from caller cancellation) and caches only after success, so `serve` starts without network access to the issuer and retries automatically after transient failures.

The short-lived PKCE transaction (`state`, `nonce`, `code_verifier`, `next` path) stays in an unsigned, base64url-encoded JSON `HttpOnly`, `SameSite=Lax` `fb_oidc_tx` cookie rather than an `app.oidc_transaction` table. Leaving this cookie unsigned is acceptable because `code_verifier`, `state` and `nonce` are bound to the single-use authorization request at the identity provider: forging the cookie cannot bypass PKCE verification, the provider's ID token signature and nonce check, or `OIDC_ALLOWED_SUBS`, and `next` is re-sanitized to a safe local path on callback. Callback errors redirect to `/login?error=access_denied|invalid_state|auth_failed`.

Verified ID tokens require a non-empty `email` claim and are checked against `OIDC_ALLOWED_SUBS`; the allow-list is also re-checked on every session lookup so removing a subject takes effect immediately. Successful login creates a server-side row in `app.session` storing only the SHA-256 hash of a 32-byte random cookie token and issues an `HttpOnly`, `SameSite=Lax` `fb_session` cookie (`Secure` enabled by default, `MaxAge` set to the hard TTL) with throttled sliding expiration up to the hard cap. All `/api/*` routes fail closed by default except the explicit public allow-list (`GET /api/health`, `GET /api/auth/login`, `GET /api/auth/callback`); `/api/auth/*` and `/api/me` set `Cache-Control: no-store`, and mutating calls require a constant-time `X-CSRF-Token` header. Echo extracts client IPs from `X-Forwarded-For` only when the peer is on loopback, link-local or private networks, and applies its built-in per-IP rate limiter on `/api/auth/*`. Local development and CI run [Dex](https://dexidp.io) as a real OIDC provider with no mock-auth code path in the service.

## Alternatives

- **Stateless JWT cookies:** avoid a database lookup per request, but cannot be revoked immediately on logout or compromise and grow cookie headers.
- **Server-side `app.oidc_transaction` table:** adds single-use server state for login transactions, but OIDC authorization codes are already single-use at the provider and login is gated by an explicit subject allow-list.
- **Provider-specific SDK or header-injection proxy:** couples the backend to one deployment ingress or identity vendor and prevents standalone local testing.
- **Eager OIDC discovery at startup:** fails pod boot if the identity provider restarts or starts after the backend.
- **Development mock-login bypass:** avoids running Dex locally, but introduces a conditional auth bypass into production code. Running Dex locally has slightly higher setup cost and wins on production parity.

## Consequences

- Every authenticated request queries `app.session` to verify revocation, expiration and `OIDC_ALLOWED_SUBS`, and slides `expires_at` up to `hard_expires_at` (throttled to at most once every 5 minutes).
- All `/api/auth/*` routes remain under the single `/api` prefix so the reverse proxy needs only one backend path rule.
- Operators must configure `OIDC_ALLOWED_SUBS`; an empty allow-list denies all logins and active sessions by default.
