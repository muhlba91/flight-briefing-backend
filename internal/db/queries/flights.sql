-- name: CreateQuickCheckFlight :one
INSERT INTO app.flight (
    id, user_id, title, target_aerodrome, etd_utc, etd_before_min, etd_after_min, registration_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at;

-- name: GetFlightByID :one
SELECT
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at
FROM app.flight
WHERE id = $1 AND user_id = $2;

-- name: GetFlightByIDForUpdate :one
SELECT
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at
FROM app.flight
WHERE id = $1 AND user_id = $2
FOR UPDATE;

-- name: ListFlightsByUser :many
SELECT
    f.id,
    f.user_id,
    f.title,
    f.route_id,
    f.target_aerodrome,
    f.etd_utc,
    f.etd_before_min,
    f.etd_after_min,
    f.alternate_icao,
    f.registration_id,
    f.keep,
    f.keep_until,
    f.briefed_snapshot_id,
    f.briefed_at,
    f.created_at,
    f.updated_at,
    latest.id AS latest_snapshot_id,
    latest.version_no AS latest_snapshot_version_no,
    latest.created_at AS latest_snapshot_created_at,
    latest.overall AS latest_snapshot_overall,
    latest.auto_direction AS latest_snapshot_auto_direction,
    latest.oldest_input_at AS latest_snapshot_oldest_input_at,
    earliest_green.stale_at AS earliest_green_stale_at,
    COALESCE(seq.seq, 0)::bigint AS sequence,
    job.id AS job_id,
    job.trigger AS job_trigger,
    job.state AS job_state,
    job.error_code AS job_error_code,
    job.progress AS job_progress,
    job.enqueued_at AS job_enqueued_at,
    job.started_at AS job_started_at,
    job.finished_at AS job_finished_at,
    job.expires_at AS job_expires_at,
    COALESCE((
        SELECT j.state IN ('failed', 'expired')
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
          AND j.state IN ('succeeded', 'failed', 'expired')
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    ), false)::boolean AS last_run_failed,
    COALESCE((
        SELECT bool_or(fn.exceeds_red)
        FROM app.finding fn
        WHERE fn.snapshot_id = latest.id
    ), false)::boolean AS has_exceeds_red
FROM app.flight f
LEFT JOIN app.briefing_snapshot latest
    ON latest.flight_id = f.id
   AND latest.version_no = (
       SELECT MAX(bs.version_no)
       FROM app.briefing_snapshot bs
       WHERE bs.flight_id = f.id
   )
LEFT JOIN LATERAL (
    SELECT fn.stale_at
    FROM app.finding fn
    WHERE fn.snapshot_id = latest.id
      AND fn.kind = 'check'
      AND fn.rating = 'green'
      AND fn.stale_at IS NOT NULL
    ORDER BY fn.stale_at ASC
    LIMIT 1
) earliest_green ON true
LEFT JOIN app.briefing_job job
    ON job.id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    )
LEFT JOIN app.flight_briefing_sequence seq ON seq.flight_id = f.id
WHERE f.user_id = $1
ORDER BY f.etd_utc DESC, f.created_at DESC, f.id DESC
LIMIT $2;

-- name: GetBriefingStatus :one
-- one statement, so that the sequence always matches the content
SELECT
    f.id AS flight_id,
    COALESCE(seq.seq, 0)::bigint AS sequence,
    latest.id AS latest_snapshot_id,
    job.id AS job_id,
    job.trigger AS job_trigger,
    job.state AS job_state,
    job.error_code AS job_error_code,
    job.progress AS job_progress,
    job.enqueued_at AS job_enqueued_at,
    job.started_at AS job_started_at,
    job.finished_at AS job_finished_at,
    job.expires_at AS job_expires_at,
    COALESCE((
        SELECT j.state IN ('failed', 'expired')
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
          AND j.state IN ('succeeded', 'failed', 'expired')
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    ), false)::boolean AS last_run_failed
FROM app.flight f
LEFT JOIN app.flight_briefing_sequence seq ON seq.flight_id = f.id
LEFT JOIN app.briefing_snapshot latest
    ON latest.flight_id = f.id
   AND latest.version_no = (
       SELECT MAX(bs.version_no)
       FROM app.briefing_snapshot bs
       WHERE bs.flight_id = f.id
   )
LEFT JOIN app.briefing_job job
    ON job.id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    )
WHERE f.id = $1 AND f.user_id = $2;

-- name: ListRecentFlightAerodromes :many
SELECT target_aerodrome::text AS target_aerodrome
FROM app.flight
WHERE user_id = $1 AND target_aerodrome IS NOT NULL
GROUP BY target_aerodrome
ORDER BY max(created_at) DESC, target_aerodrome ASC
LIMIT 5;

-- name: MarkFlightBriefed :one
UPDATE app.flight
SET briefed_snapshot_id = sqlc.arg('briefed_snapshot_id')::uuid,
    briefed_at = sqlc.arg('briefed_at')::timestamptz,
    updated_at = now()
WHERE id = $1 AND user_id = $2
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at;

-- name: UnmarkFlightBriefed :one
UPDATE app.flight
SET briefed_snapshot_id = NULL,
    briefed_at = NULL,
    updated_at = now()
WHERE id = $1 AND user_id = $2
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at;

-- name: DeleteFlightByID :execrows
DELETE FROM app.flight
WHERE id = $1 AND user_id = $2;
