-- name: CreateQuickCheckFlight :one
INSERT INTO app.flight (id, user_id, title, target_aerodrome, etd_utc, registration_id)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, user_id, title, route_id, target_aerodrome, etd_utc, registration_id, created_at, updated_at;

-- name: CreateBriefingSnapshot :one
INSERT INTO app.briefing_snapshot (
    id, flight_id, version_no, supersedes_id, trigger, overall, auto_direction,
    inputs_status, flight_params, computed, app_version, oldest_input_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING id, flight_id, version_no, supersedes_id, trigger, created_at, overall, auto_direction, app_version;

-- name: CreateFinding :one
INSERT INTO app.finding (
    id, snapshot_id, kind, check_code, note_id, subject, rating, sub_type,
    basis, reason, values, exceeds_red, stale_at, input_ids
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING id, snapshot_id, kind, check_code, note_id, subject, rating, sub_type, basis, reason;

-- name: SetDeleteReason :exec
SELECT set_config('app.delete_reason', $1::text, true);

-- name: DeleteBriefingSnapshotByID :execrows
DELETE FROM app.briefing_snapshot s
USING app.flight f
WHERE s.flight_id = f.id
  AND s.id = $1
  AND f.user_id = $2;
