-- name: LockUserForUpdate :one
SELECT id
FROM app.app_user
WHERE id = $1
FOR NO KEY UPDATE;

-- name: UpsertUser :one
INSERT INTO app.app_user (id, oidc_sub, email, last_login_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (oidc_sub) DO UPDATE
SET email = EXCLUDED.email,
    last_login_at = now()
RETURNING id, oidc_sub, email, created_at, last_login_at;

-- name: CreateSession :one
INSERT INTO app.session (id, user_id, token_hash, csrf_token, expires_at, hard_expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, user_id, token_hash, csrf_token, created_at, last_seen_at, expires_at, hard_expires_at, revoked_at;

-- name: GetActiveSessionByTokenHash :one
SELECT
    s.id,
    s.user_id,
    s.token_hash,
    s.csrf_token,
    s.created_at,
    s.last_seen_at,
    s.expires_at,
    s.hard_expires_at,
    u.oidc_sub,
    u.email
FROM app.session s
JOIN app.app_user u ON u.id = s.user_id
WHERE s.token_hash = $1
  AND s.revoked_at IS NULL
  AND s.expires_at > now()
  AND s.hard_expires_at > now();

-- name: TouchSession :exec
UPDATE app.session
SET last_seen_at = now(),
    expires_at = LEAST(sqlc.arg('new_expires_at')::timestamptz, hard_expires_at)
WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: RevokeSession :exec
-- the cleanup deletes by expires_at, so a revoked session expires with it
UPDATE app.session
SET revoked_at = now(), expires_at = LEAST(expires_at, now())
WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: DeleteExpiredSessions :execrows
DELETE FROM app.session
WHERE id IN (
    SELECT s.id
    FROM app.session s
    WHERE s.expires_at <= statement_timestamp()
    ORDER BY s.expires_at
    LIMIT sqlc.arg('batch_size')::integer
    FOR UPDATE SKIP LOCKED
);
