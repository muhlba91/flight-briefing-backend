-- name: CreateQuickCheckFlight :one
INSERT INTO app.flight (
    id, user_id, title, target_aerodrome, etd_utc, etd_before_min, etd_after_min, registration_id,
    description
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options;

-- name: GetFlightByID :one
SELECT
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options
FROM app.flight
WHERE id = $1 AND user_id = $2;

-- name: GetFlightByIDForUpdate :one
SELECT
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options
FROM app.flight
WHERE id = $1 AND user_id = $2
FOR UPDATE;

-- name: ListFlightsByUser :many
-- the detail of a flight reads the four changed flags here too, so that list and detail cannot differ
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
    COALESCE(f.version_floor, 0)::integer AS version_floor,
    -- null for quick checks; of an end of a route only code and name can be null
    departure.icao AS departure_icao,
    departure.name AS departure_name,
    departure.lat AS departure_lat,
    departure.lon AS departure_lon,
    destination.icao AS destination_icao,
    destination.name AS destination_name,
    destination.lat AS destination_lat,
    destination.lon AS destination_lon,
    latest.id AS latest_snapshot_id,
    latest.version_no AS latest_snapshot_version_no,
    latest.created_at AS latest_snapshot_created_at,
    latest.overall AS latest_snapshot_overall,
    latest.auto_direction AS latest_snapshot_auto_direction,
    latest.oldest_input_at AS latest_snapshot_oldest_input_at,
    earliest_green.stale_at AS earliest_green_stale_at,
    earliest_weather.stale_at AS earliest_stale_at,
    latest.computed AS latest_snapshot_computed,
    carried.fetched_at AS carried_fetched_at,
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
    last_run.state AS last_run_state,
    last_run.error_code AS last_run_error_code,
    last_run.finished_at AS last_run_finished_at,
    COALESCE((
        SELECT bool_or(fn.exceeds_red)
        FROM app.finding fn
        WHERE fn.snapshot_id = latest.id
    ), false)::boolean AS has_exceeds_red,
    -- a snapshot without a minima reference used the defaults, so any saved revision differs from it
    (latest.id IS NOT NULL AND (
        SELECT m.data_hash
        FROM app.personal_minima_revision m
        WHERE m.user_id = $1
        ORDER BY m.rev_no DESC
        LIMIT 1
    ) IS DISTINCT FROM (
        SELECT sr.hash
        FROM app.snapshot_reference sr
        WHERE sr.snapshot_id = latest.id AND sr.kind = 'profile' AND sr.label = 'personal_minima'
        LIMIT 1
    ))::boolean AS minima_changed,
    -- unchanged only when both references match, so that a missing reference or revision counts as a change.
    -- deleted registrations and types are included, as in a refresh
    (latest.id IS NOT NULL AND f.registration_id IS NOT NULL AND NOT (
        EXISTS (
            SELECT 1
            FROM app.registration r
            JOIN LATERAL (
                SELECT tr.data_hash, tr.status
                FROM app.aircraft_type_revision tr
                WHERE tr.type_id = r.type_id
                ORDER BY tr.rev_no DESC
                LIMIT 1
            ) type_rev ON true
            JOIN app.snapshot_reference sr
                ON sr.snapshot_id = latest.id
               AND sr.kind = 'profile'
               AND starts_with(sr.label, 'aircraft_type:')
               AND sr.hash = type_rev.data_hash
               AND sr.unverified = (type_rev.status = 'unverified')
            WHERE r.id = f.registration_id AND r.user_id = f.user_id
        )
        AND EXISTS (
            SELECT 1
            FROM app.registration r
            JOIN LATERAL (
                SELECT rr.data_hash, rr.status
                FROM app.registration_revision rr
                WHERE rr.registration_id = r.id
                ORDER BY rr.rev_no DESC
                LIMIT 1
            ) reg_rev ON true
            JOIN app.snapshot_reference sr
                ON sr.snapshot_id = latest.id
               AND sr.kind = 'profile'
               AND starts_with(sr.label, 'registration:')
               AND sr.hash = reg_rev.data_hash
               AND sr.unverified = (reg_rev.status = 'unverified')
            WHERE r.id = f.registration_id AND r.user_id = f.user_id
        )
    ))::boolean AS aircraft_changed,
    -- unchanged only when the snapshot cites the current version of an enabled seed with its hash, so that a missing
    -- citation counts as a change. The hash leaves out the end date, so that the version must also not end before the
    -- date which the snapshot used. Without that date the comparison is null and counts as a change
    (latest.id IS NOT NULL AND NOT EXISTS (
        SELECT 1
        FROM app.snapshot_reference sr
        JOIN reference.source_manifest sm
            ON sm.source = 'seed' AND sm.enabled AND sm.current_version_id = sr.ref_id
        JOIN reference.reference_version rv ON rv.id = sm.current_version_id AND rv.hash = sr.hash
            AND rv.valid_to >= (latest.computed ->> 'seed_valid_to')::date
        WHERE sr.snapshot_id = latest.id AND sr.kind = 'reference'
    ))::boolean AS reference_data_changed,
    -- a route briefing records the settings it used, also none; a missing record, other settings than the flight
    -- has and a setting which the current type does not have count as a change
    (latest.id IS NOT NULL AND f.route_id IS NOT NULL AND (
        f.perf_options IS NULL
        OR latest.flight_params -> 'perf_options' IS DISTINCT FROM f.perf_options
        OR EXISTS (
            SELECT 1
            FROM jsonb_array_elements_text(f.perf_options -> 'options') AS chosen(key)
            WHERE NOT COALESCE((
                SELECT jsonb_exists(tr.data -> 'cruise_profiles' -> 'profiles', chosen.key)
                FROM app.registration r
                JOIN app.aircraft_type_revision tr ON tr.type_id = r.type_id
                WHERE r.id = f.registration_id AND r.user_id = f.user_id
                ORDER BY tr.rev_no DESC
                LIMIT 1
            ), false)
        )
    ))::boolean AS cruise_settings_changed
FROM app.flight f
LEFT JOIN app.briefing_snapshot latest
    ON latest.flight_id = f.id
   AND latest.version_no = (
       SELECT MAX(bs.version_no)
       FROM app.briefing_snapshot bs
       -- the snapshots up to the floor were made for values which the flight no longer has
       WHERE bs.flight_id = f.id AND bs.version_no > COALESCE(f.version_floor, 0)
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
-- daylight is no weather check, and an unknown one rates nothing which could run out
LEFT JOIN LATERAL (
    SELECT fn.stale_at
    FROM app.finding fn
    WHERE fn.snapshot_id = latest.id
      AND fn.kind = 'check'
      AND fn.check_code <> 'daylight'
      AND fn.rating <> 'unknown'
      AND fn.stale_at IS NOT NULL
    ORDER BY fn.stale_at ASC
    LIMIT 1
) earliest_weather ON true
-- the oldest report which the snapshot carried over from an earlier one
LEFT JOIN app.snapshot_input carried
    ON carried.id = (
        SELECT si.id
        FROM app.snapshot_input si
        WHERE si.snapshot_id = latest.id
          AND si.payload ->> 'carried_over' = 'true'
        ORDER BY si.fetched_at ASC
        LIMIT 1
    )
LEFT JOIN app.briefing_job job
    ON job.id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    )
LEFT JOIN app.briefing_job last_run
    ON last_run.id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
          AND j.state IN ('succeeded', 'failed', 'expired')
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    )
LEFT JOIN app.flight_briefing_sequence seq ON seq.flight_id = f.id
LEFT JOIN app.route_waypoint departure ON departure.route_id = f.route_id AND departure.seq = 0
LEFT JOIN app.route_waypoint destination
    ON destination.route_id = f.route_id
   AND destination.seq = (SELECT MAX(w.seq) FROM app.route_waypoint w WHERE w.route_id = f.route_id)
WHERE f.user_id = $1
  AND (sqlc.narg('flight_id')::uuid IS NULL OR f.id = sqlc.narg('flight_id'))
ORDER BY f.etd_utc DESC, f.created_at DESC, f.id DESC
LIMIT $2;

-- name: GetBriefingStatus :one
-- one statement, so that the sequence always matches the content
SELECT
    f.id AS flight_id,
    COALESCE(f.version_floor, 0)::integer AS version_floor,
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
    last_run.state AS last_run_state,
    last_run.error_code AS last_run_error_code,
    last_run.finished_at AS last_run_finished_at
FROM app.flight f
LEFT JOIN app.flight_briefing_sequence seq ON seq.flight_id = f.id
LEFT JOIN app.briefing_snapshot latest
    ON latest.flight_id = f.id
   AND latest.version_no = (
       SELECT MAX(bs.version_no)
       FROM app.briefing_snapshot bs
       -- the snapshots up to the floor were made for values which the flight no longer has
       WHERE bs.flight_id = f.id AND bs.version_no > COALESCE(f.version_floor, 0)
   )
LEFT JOIN app.briefing_job job
    ON job.id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
        ORDER BY j.enqueued_at DESC, j.id DESC
        LIMIT 1
    )
LEFT JOIN app.briefing_job last_run
    ON last_run.id = (
        SELECT j.id
        FROM app.briefing_job j
        WHERE j.flight_id = f.id AND j.user_id = f.user_id
          AND j.state IN ('succeeded', 'failed', 'expired')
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
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options;

-- name: UnmarkFlightBriefed :one
UPDATE app.flight
SET briefed_snapshot_id = NULL,
    briefed_at = NULL,
    updated_at = now()
WHERE id = $1 AND user_id = $2
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options;

-- name: UpdateFlight :one
-- changed removes the mark and hides every snapshot which the flight has, without comparing times
UPDATE app.flight AS f
SET title = sqlc.narg('title'),
    description = sqlc.narg('description'),
    etd_utc = sqlc.arg('etd_utc'),
    registration_id = sqlc.narg('registration_id'),
    alternate_icao = sqlc.narg('alternate_icao'),
    alternate_lat = sqlc.narg('alternate_lat'),
    alternate_lon = sqlc.narg('alternate_lon'),
    perf_options = sqlc.narg('perf_options'),
    briefed_snapshot_id = CASE WHEN sqlc.arg('changed')::boolean THEN NULL ELSE f.briefed_snapshot_id END,
    briefed_at = CASE WHEN sqlc.arg('changed')::boolean THEN NULL ELSE f.briefed_at END,
    version_floor = CASE
        WHEN sqlc.arg('changed')::boolean
        THEN COALESCE(
            (SELECT MAX(bs.version_no) FROM app.briefing_snapshot bs WHERE bs.flight_id = f.id),
            f.version_floor
        )
        ELSE f.version_floor
    END,
    updated_at = now()
WHERE f.id = sqlc.arg('id') AND f.user_id = sqlc.arg('user_id')
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options;

-- name: SetFlightPerfOptions :one
-- changed removes the mark and hides every snapshot which the flight has, as for any changed flight
UPDATE app.flight AS f
SET perf_options = sqlc.narg('perf_options'),
    briefed_snapshot_id = CASE WHEN sqlc.arg('changed')::boolean THEN NULL ELSE f.briefed_snapshot_id END,
    briefed_at = CASE WHEN sqlc.arg('changed')::boolean THEN NULL ELSE f.briefed_at END,
    version_floor = CASE
        WHEN sqlc.arg('changed')::boolean
        THEN COALESCE(
            (SELECT MAX(bs.version_no) FROM app.briefing_snapshot bs WHERE bs.flight_id = f.id),
            f.version_floor
        )
        ELSE f.version_floor
    END,
    updated_at = now()
WHERE f.id = sqlc.arg('id') AND f.user_id = sqlc.arg('user_id')
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options;

-- name: DeleteFlightByID :execrows
DELETE FROM app.flight
WHERE id = $1 AND user_id = $2;

-- name: CreateRoute :exec
INSERT INTO app.route (
    id, user_id, name, source_format, plan_meta, source_file, source_sha256, gpx_file, gpx_sha256
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: CreateRouteWaypoints :copyfrom
INSERT INTO app.route_waypoint (id, route_id, seq, name, icao, lat, lon, altitude_ft, altitude_ref, kind)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: CreateRouteFlight :one
INSERT INTO app.flight (
    id, user_id, title, route_id, etd_utc, etd_before_min, etd_after_min, registration_id,
    description, alternate_icao, alternate_lat, alternate_lon, perf_options
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING
    id, user_id, title, route_id, target_aerodrome, etd_utc,
    etd_before_min, etd_after_min, alternate_icao, registration_id,
    keep, keep_until, briefed_snapshot_id, briefed_at, created_at, updated_at, description,
    alternate_lat, alternate_lon, version_floor, perf_options;

-- name: GetRoute :one
-- the files are not read: no answer and no briefing needs their content
SELECT name, plan_meta
FROM app.route
WHERE id = $1 AND user_id = $2;

-- name: UpdateRouteMeta :exec
UPDATE app.route
SET plan_meta = $3
WHERE id = $1 AND user_id = $2;

-- name: ListRouteWaypoints :many
SELECT w.seq, w.name, w.icao, w.lat, w.lon, w.altitude_ft, w.altitude_ref, w.kind
FROM app.route_waypoint w
JOIN app.route r ON r.id = w.route_id
WHERE w.route_id = $1 AND r.user_id = $2
ORDER BY w.seq;

-- name: DeleteRoute :execrows
DELETE FROM app.route
WHERE id = $1 AND user_id = $2;
