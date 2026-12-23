-- name: EnqueueBriefingJob :one
INSERT INTO app.briefing_job (id, flight_id, user_id, trigger, state, enqueued_at, expires_at)
SELECT
    sqlc.arg('id')::uuid, f.id, f.user_id, sqlc.arg('trigger')::text, 'queued',
    statement_timestamp(), statement_timestamp() + make_interval(secs => sqlc.arg('max_age_seconds')::double precision)
FROM app.flight f
WHERE f.id = sqlc.arg('flight_id')::uuid AND f.user_id = sqlc.arg('user_id')::uuid
ON CONFLICT (flight_id) WHERE state IN ('queued', 'running') DO NOTHING
RETURNING
    id, flight_id, user_id, trigger, state, attempt, claimed_by, lease_until, progress, error_code,
    cancel_reason, snapshot_id, enqueued_at, started_at, finished_at, expires_at, retain_until;

-- name: GetActiveBriefingJobByFlightID :one
SELECT
    id, flight_id, user_id, trigger, state, attempt, claimed_by, lease_until, progress, error_code,
    cancel_reason, snapshot_id, enqueued_at, started_at, finished_at, expires_at, retain_until
FROM app.briefing_job
WHERE flight_id = $1 AND user_id = $2 AND state IN ('queued', 'running');

-- name: ExpireOverdueBriefingJob :execrows
UPDATE app.briefing_job
SET state = 'expired',
    claimed_by = NULL,
    lease_until = NULL,
    finished_at = statement_timestamp(),
    retain_until = statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
WHERE flight_id = sqlc.arg('flight_id')
  AND user_id = sqlc.arg('user_id')
  AND state IN ('queued', 'running')
  AND expires_at <= statement_timestamp();

-- name: ClaimNextBriefingJob :one
-- this build cannot evaluate routes or alternates, and an instance of it can still run during an upgrade
WITH next AS MATERIALIZED (
    SELECT c.id
    FROM app.briefing_job c
    JOIN app.flight f ON f.id = c.flight_id
    WHERE c.state = 'queued'
      AND c.expires_at > statement_timestamp()
      AND c.attempt < sqlc.arg('max_attempts')::integer
      AND f.route_id IS NULL
      AND f.alternate_icao IS NULL
    ORDER BY c.enqueued_at, c.id
    LIMIT 1
    FOR UPDATE OF c SKIP LOCKED
)
UPDATE app.briefing_job j
SET state = 'running',
    attempt = j.attempt + 1,
    claimed_by = sqlc.arg('claimed_by')::text,
    lease_until = statement_timestamp() + make_interval(secs => sqlc.arg('lease_seconds')::double precision),
    started_at = statement_timestamp()
FROM next
WHERE j.id = next.id
RETURNING
    j.id, j.flight_id, j.user_id, j.trigger, j.state, j.attempt, j.claimed_by, j.lease_until,
    j.progress, j.error_code, j.cancel_reason, j.snapshot_id, j.enqueued_at, j.started_at,
    j.finished_at, j.expires_at, j.retain_until;

-- name: RenewBriefingJobLease :execrows
UPDATE app.briefing_job
SET lease_until = statement_timestamp() + make_interval(secs => sqlc.arg('lease_seconds')::double precision)
WHERE id = sqlc.arg('id')
  AND state = 'running'
  AND claimed_by = sqlc.arg('claimed_by')::text
  AND attempt = sqlc.arg('attempt')
  AND expires_at > statement_timestamp();

-- name: FinishBriefingJobSucceeded :execrows
UPDATE app.briefing_job
SET state = 'succeeded',
    claimed_by = NULL,
    lease_until = NULL,
    error_code = NULL,
    finished_at = statement_timestamp(),
    retain_until = statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
WHERE id = sqlc.arg('id')
  AND state = 'running'
  AND claimed_by = sqlc.arg('claimed_by')::text
  AND attempt = sqlc.arg('attempt')
  AND expires_at > statement_timestamp();

-- name: SetBriefingJobSnapshot :execrows
UPDATE app.briefing_job
SET snapshot_id = sqlc.arg('snapshot_id')::uuid
WHERE id = sqlc.arg('id') AND state = 'succeeded';

-- name: FailBriefingJob :execrows
UPDATE app.briefing_job
SET state = 'failed',
    claimed_by = NULL,
    lease_until = NULL,
    error_code = sqlc.arg('error_code')::text,
    finished_at = statement_timestamp(),
    retain_until = statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
WHERE id = sqlc.arg('id')
  AND state = 'running'
  AND claimed_by = sqlc.arg('claimed_by')::text
  AND attempt = sqlc.arg('attempt');

-- name: RequeueBriefingJob :execrows
UPDATE app.briefing_job
SET state = 'queued',
    claimed_by = NULL,
    lease_until = NULL,
    progress = '{}'::jsonb
WHERE id = sqlc.arg('id')
  AND state = 'running'
  AND claimed_by = sqlc.arg('claimed_by')::text
  AND attempt = sqlc.arg('attempt');

-- name: ReleaseBriefingJobsByWorker :many
UPDATE app.briefing_job
SET state = CASE
        WHEN expires_at <= statement_timestamp() THEN 'expired'
        WHEN attempt < sqlc.arg('max_attempts')::integer THEN 'queued'
        ELSE 'failed'
    END,
    claimed_by = NULL,
    lease_until = NULL,
    progress = '{}'::jsonb,
    error_code = CASE
        WHEN expires_at > statement_timestamp() AND attempt >= sqlc.arg('max_attempts')::integer
        THEN sqlc.arg('error_code')::text
    END,
    finished_at = CASE
        WHEN expires_at <= statement_timestamp() OR attempt >= sqlc.arg('max_attempts')::integer
        THEN statement_timestamp()
    END,
    retain_until = CASE
        WHEN expires_at <= statement_timestamp() OR attempt >= sqlc.arg('max_attempts')::integer
        THEN statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
    END
WHERE state = 'running' AND claimed_by = sqlc.arg('claimed_by')::text
RETURNING
    id, flight_id, user_id, trigger, state, attempt, claimed_by, lease_until, progress, error_code,
    cancel_reason, snapshot_id, enqueued_at, started_at, finished_at, expires_at, retain_until;

-- name: CancelBriefingJobByUser :one
UPDATE app.briefing_job
SET state = 'canceled',
    cancel_reason = 'user',
    claimed_by = NULL,
    lease_until = NULL,
    finished_at = statement_timestamp(),
    retain_until = statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
WHERE id = sqlc.arg('id')
  AND flight_id = sqlc.arg('flight_id')
  AND user_id = sqlc.arg('user_id')
  AND state IN ('queued', 'running')
RETURNING
    id, flight_id, user_id, trigger, state, attempt, claimed_by, lease_until, progress, error_code,
    cancel_reason, snapshot_id, enqueued_at, started_at, finished_at, expires_at, retain_until;

-- name: SweepStaleBriefingJob :one
WITH stale AS MATERIALIZED (
    SELECT
        id,
        CASE
            WHEN expires_at <= statement_timestamp() THEN 'expired'
            WHEN attempt < sqlc.arg('max_attempts')::integer THEN 'queued'
            ELSE 'failed'
        END AS next_state
    FROM app.briefing_job
    WHERE (state IN ('queued', 'running') AND expires_at <= statement_timestamp())
       OR (state = 'running' AND lease_until <= statement_timestamp())
    ORDER BY enqueued_at, id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE app.briefing_job j
SET state = stale.next_state,
    claimed_by = NULL,
    lease_until = NULL,
    progress = CASE WHEN stale.next_state = 'queued' THEN '{}'::jsonb ELSE j.progress END,
    error_code = CASE WHEN stale.next_state = 'failed' THEN sqlc.arg('error_code')::text END,
    finished_at = CASE WHEN stale.next_state <> 'queued' THEN statement_timestamp() END,
    retain_until = CASE
        WHEN stale.next_state <> 'queued'
        THEN statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
    END
FROM stale
WHERE j.id = stale.id
RETURNING
    j.id, j.flight_id, j.user_id, j.trigger, j.state, j.attempt, j.claimed_by, j.lease_until,
    j.progress, j.error_code, j.cancel_reason, j.snapshot_id, j.enqueued_at, j.started_at,
    j.finished_at, j.expires_at, j.retain_until;

-- name: DeleteRetiredBriefingJobs :execrows
DELETE FROM app.briefing_job
WHERE id IN (
    SELECT id
    FROM app.briefing_job
    WHERE retain_until <= statement_timestamp()
    ORDER BY retain_until
    LIMIT sqlc.arg('batch_size')::integer
    FOR UPDATE SKIP LOCKED
);

-- name: UpsertFlightBriefingSequence :one
-- inserting takes a key share lock on the flight: only for callers that hold the flight lock or created the flight
INSERT INTO app.flight_briefing_sequence AS s (flight_id, seq)
VALUES ($1, 1)
ON CONFLICT (flight_id) DO UPDATE SET seq = s.seq + 1
RETURNING seq;

-- name: RaiseFlightBriefingSequence :one
UPDATE app.flight_briefing_sequence
SET seq = seq + 1
WHERE flight_id = $1
RETURNING seq;

-- name: GetBriefingQueueStats :one
SELECT
    count(*) AS queued_count,
    GREATEST(EXTRACT(EPOCH FROM statement_timestamp() - min(enqueued_at)), 0)::double precision AS oldest_age_seconds
FROM app.briefing_job
WHERE state = 'queued';

-- name: DeleteBriefingJobsByFlightID :exec
DELETE FROM app.briefing_job
WHERE flight_id = $1 AND user_id = $2;
