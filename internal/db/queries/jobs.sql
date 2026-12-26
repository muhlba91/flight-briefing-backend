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
-- the lock keeps the job active until the caller's transaction ends
SELECT
    id, flight_id, user_id, trigger, state, attempt, claimed_by, lease_until, progress, error_code,
    cancel_reason, snapshot_id, enqueued_at, started_at, finished_at, expires_at, retain_until
FROM app.briefing_job
WHERE flight_id = $1 AND user_id = $2 AND state IN ('queued', 'running')
FOR SHARE;

-- name: HasBriefingJob :one
SELECT EXISTS (
    SELECT 1 FROM app.briefing_job
    WHERE id = sqlc.arg('id') AND flight_id = sqlc.arg('flight_id') AND user_id = sqlc.arg('user_id')
);

-- name: GetRefreshCooldownRemaining :one
SELECT GREATEST(
    sqlc.arg('cooldown_seconds')::double precision - EXTRACT(EPOCH FROM statement_timestamp() - finished_at), 0
)::double precision AS remaining_seconds
FROM app.briefing_job
WHERE id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = sqlc.arg('flight_id') AND j.user_id = sqlc.arg('user_id')
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    )
  AND state = 'succeeded';

-- name: ListBriefingJobsByUser :many
-- the claim of a job (claimed_by, lease_until) is not selected, so that it cannot reach a client
SELECT
    j.id, j.trigger, j.state, j.attempt, j.error_code, j.progress, j.enqueued_at, j.started_at, j.finished_at,
    j.expires_at, j.retain_until, f.id AS flight_id, f.title, f.target_aerodrome, f.etd_utc,
    COALESCE(f.version_floor, 0)::integer AS version_floor,
    departure.icao AS departure_icao, departure.name AS departure_name,
    departure.lat AS departure_lat, departure.lon AS departure_lon,
    destination.icao AS destination_icao, destination.name AS destination_name,
    destination.lat AS destination_lat, destination.lon AS destination_lon
FROM app.briefing_job j
JOIN app.flight f ON f.id = j.flight_id AND f.user_id = j.user_id
LEFT JOIN app.route_waypoint departure ON departure.route_id = f.route_id AND departure.seq = 0
LEFT JOIN app.route_waypoint destination
    ON destination.route_id = f.route_id
   AND destination.seq = (SELECT MAX(w.seq) FROM app.route_waypoint w WHERE w.route_id = f.route_id)
WHERE j.user_id = sqlc.arg('user_id')
ORDER BY j.enqueued_at DESC, j.id DESC
LIMIT sqlc.arg('max_rows');

-- name: CountQueuedBriefingJobs :one
-- the total spans all users, it limits the queue of the service
SELECT
    count(*) FILTER (WHERE user_id = sqlc.arg('user_id')) AS user_count,
    count(*) AS total_count
FROM app.briefing_job
WHERE state = 'queued';

-- name: SetBriefingJobProgress :execrows
UPDATE app.briefing_job
SET progress = sqlc.arg('progress')
WHERE id = sqlc.arg('id')
  AND state = 'running'
  AND claimed_by = sqlc.arg('claimed_by')::text
  AND attempt = sqlc.arg('attempt')
  AND expires_at > statement_timestamp();

-- name: ExpireOverdueBriefingJob :one
UPDATE app.briefing_job
SET state = 'expired',
    claimed_by = NULL,
    lease_until = NULL,
    finished_at = statement_timestamp(),
    retain_until = statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
WHERE flight_id = sqlc.arg('flight_id')
  AND user_id = sqlc.arg('user_id')
  AND state IN ('queued', 'running')
  AND expires_at <= statement_timestamp()
RETURNING
    id, flight_id, user_id, trigger, state, attempt, claimed_by, lease_until,
    progress, error_code, cancel_reason, snapshot_id, enqueued_at, started_at,
    finished_at, expires_at, retain_until;

-- name: ClaimNextBriefingJob :one
WITH next AS MATERIALIZED (
    SELECT c.id
    FROM app.briefing_job c
    WHERE c.state = 'queued'
      AND c.expires_at > statement_timestamp()
      AND c.attempt < sqlc.arg('max_attempts')::integer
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

-- name: RequeueBriefingJob :one
-- an overdue job expires instead, because no worker would claim it again
UPDATE app.briefing_job
SET state = CASE WHEN expires_at <= statement_timestamp() THEN 'expired' ELSE 'queued' END,
    claimed_by = NULL,
    lease_until = NULL,
    progress = CASE WHEN expires_at <= statement_timestamp() THEN progress ELSE '{}'::jsonb END,
    finished_at = CASE WHEN expires_at <= statement_timestamp() THEN statement_timestamp() END,
    retain_until = CASE
        WHEN expires_at <= statement_timestamp()
        THEN statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
    END
WHERE id = sqlc.arg('id')
  AND state = 'running'
  AND claimed_by = sqlc.arg('claimed_by')::text
  AND attempt = sqlc.arg('attempt')
RETURNING state;

-- name: ReleaseBriefingJobsByWorker :many
UPDATE app.briefing_job
SET state = CASE
        WHEN expires_at <= statement_timestamp() THEN 'expired'
        WHEN attempt < sqlc.arg('max_attempts')::integer THEN 'queued'
        ELSE 'failed'
    END,
    claimed_by = NULL,
    lease_until = NULL,
    progress = CASE
        WHEN expires_at > statement_timestamp() AND attempt < sqlc.arg('max_attempts')::integer THEN '{}'::jsonb
        ELSE progress
    END,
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

-- name: CancelBriefingJob :one
-- without an id the active job of the flight. an overdue job expires instead, so that a cancel cannot hide a failed
-- refresh
UPDATE app.briefing_job
SET state = CASE WHEN expires_at <= statement_timestamp() THEN 'expired' ELSE 'canceled' END,
    cancel_reason = CASE WHEN expires_at > statement_timestamp() THEN sqlc.arg('cancel_reason')::text END,
    claimed_by = NULL,
    lease_until = NULL,
    finished_at = statement_timestamp(),
    retain_until = statement_timestamp() + make_interval(secs => sqlc.arg('retention_seconds')::double precision)
WHERE (sqlc.narg('id')::uuid IS NULL OR id = sqlc.narg('id'))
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
-- keeps the failed or expired job behind last_run_failed until a later job of the flight ends with a result or a
-- change replaces it, and a succeeded job or one of a change until the failed or expired ones before it are gone, so
-- that none of them counts as the last run
DELETE FROM app.briefing_job
WHERE id IN (
    SELECT job.id
    FROM app.briefing_job job
    WHERE job.retain_until <= statement_timestamp()
      AND (
          (job.state = 'canceled' AND job.trigger <> 'edit')
          OR ((job.state = 'succeeded' OR (job.state = 'canceled' AND job.trigger = 'edit')) AND NOT EXISTS (
              SELECT 1
              FROM app.briefing_job earlier
              WHERE earlier.flight_id = job.flight_id
                AND earlier.state IN ('failed', 'expired')
                AND (earlier.enqueued_at, earlier.id) < (job.enqueued_at, job.id)
          ))
          OR (job.state IN ('failed', 'expired') AND EXISTS (
              SELECT 1
              FROM app.briefing_job later
              WHERE later.flight_id = job.flight_id
                AND (later.state IN ('succeeded', 'failed', 'expired') OR later.trigger = 'edit')
                AND (later.enqueued_at, later.id) > (job.enqueued_at, job.id)
          ))
      )
    ORDER BY job.retain_until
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
