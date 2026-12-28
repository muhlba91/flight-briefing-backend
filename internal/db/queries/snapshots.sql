-- name: GetNextSnapshotVersionNo :one
SELECT (COALESCE(MAX(bs.version_no), 0) + 1)::integer AS next_version_no
FROM app.briefing_snapshot bs
JOIN app.flight f ON f.id = bs.flight_id
WHERE bs.flight_id = $1 AND f.user_id = $2;

-- name: CreateBriefingSnapshot :one
INSERT INTO app.briefing_snapshot (
    id, flight_id, version_no, supersedes_id, trigger, overall, auto_direction,
    inputs_status, flight_params, computed, app_version, oldest_input_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING
    id, flight_id, version_no, supersedes_id, trigger, created_at,
    overall, auto_direction, inputs_status, flight_params, computed,
    app_version, oldest_input_at;

-- name: GetLatestSnapshotByFlightID :one
SELECT
    s.id, s.flight_id, s.version_no, s.supersedes_id, s.trigger, s.created_at,
    s.overall, s.auto_direction, s.inputs_status, s.flight_params, s.computed,
    s.app_version, s.oldest_input_at
FROM app.briefing_snapshot s
JOIN app.flight f ON f.id = s.flight_id
WHERE s.flight_id = $1 AND f.user_id = $2 AND s.version_no > COALESCE(f.version_floor, 0)
ORDER BY s.version_no DESC
LIMIT 1;

-- name: GetSnapshotByID :one
SELECT
    s.id, s.flight_id, s.version_no, s.supersedes_id, s.trigger, s.created_at,
    s.overall, s.auto_direction, s.inputs_status, s.flight_params, s.computed,
    s.app_version, s.oldest_input_at
FROM app.briefing_snapshot s
JOIN app.flight f ON f.id = s.flight_id
WHERE s.id = $1 AND f.user_id = $2;

-- name: CreateSnapshotInput :one
INSERT INTO app.snapshot_input (
    id, snapshot_id, source, subject, issued_at, valid_from, valid_to, fetched_at,
    status, expected_at, payload, distance_nm, bearing_deg, elev_diff_ft, station_category, subject_role
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
RETURNING
    id, snapshot_id, source, subject, issued_at, valid_from, valid_to, fetched_at,
    status, expected_at, payload, distance_nm, bearing_deg, elev_diff_ft, station_category, subject_role;

-- name: ListSnapshotInputs :many
SELECT
    i.id, i.snapshot_id, i.source, i.subject, i.issued_at, i.valid_from, i.valid_to, i.fetched_at,
    i.status, i.expected_at, i.payload, i.distance_nm, i.bearing_deg, i.elev_diff_ft, i.station_category,
    i.subject_role
FROM app.snapshot_input i
JOIN app.briefing_snapshot s ON s.id = i.snapshot_id
JOIN app.flight f ON f.id = s.flight_id
WHERE i.snapshot_id = $1 AND f.user_id = $2
ORDER BY i.id ASC;

-- name: CreateSnapshotReference :one
INSERT INTO app.snapshot_reference (
    id, snapshot_id, kind, ref_id, label, hash, unverified
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, snapshot_id, kind, ref_id, label, hash, unverified;

-- name: ListSnapshotReferences :many
SELECT
    r.id, r.snapshot_id, r.kind, r.ref_id, r.label, r.hash, r.unverified,
    v.attribution_name, v.attribution_url
FROM app.snapshot_reference r
JOIN app.briefing_snapshot s ON s.id = r.snapshot_id
JOIN app.flight f ON f.id = s.flight_id
LEFT JOIN reference.reference_version v ON r.kind = 'reference' AND v.id = r.ref_id
WHERE r.snapshot_id = $1 AND f.user_id = $2
ORDER BY r.id ASC;

-- name: CreateFinding :one
INSERT INTO app.finding (
    id, snapshot_id, kind, check_code, note_id, subject, rating, sub_type,
    basis, reason, values, exceeds_red, stale_at, input_ids, subject_role
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
RETURNING
    id, snapshot_id, kind, check_code, note_id, subject, rating, sub_type,
    basis, reason, values, exceeds_red, stale_at, input_ids, subject_role;

-- name: ListSnapshotFindings :many
SELECT
    fn.id, fn.snapshot_id, fn.kind, fn.check_code, fn.note_id, fn.subject, fn.rating,
    fn.sub_type, fn.basis, fn.reason, fn.values, fn.exceeds_red, fn.stale_at, fn.input_ids,
    fn.subject_role
FROM app.finding fn
JOIN app.briefing_snapshot s ON s.id = fn.snapshot_id
JOIN app.flight f ON f.id = s.flight_id
WHERE fn.snapshot_id = $1 AND f.user_id = $2
ORDER BY fn.id ASC;

-- name: CreateNotCheckedItem :one
INSERT INTO app.not_checked_item (
    id, snapshot_id, item, reason, resolves_at, subject, subject_role
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, snapshot_id, item, reason, resolves_at, subject, subject_role;

-- name: ListSnapshotNotCheckedItems :many
SELECT
    nc.id, nc.snapshot_id, nc.item, nc.reason, nc.resolves_at, nc.subject, nc.subject_role
FROM app.not_checked_item nc
JOIN app.briefing_snapshot s ON s.id = nc.snapshot_id
JOIN app.flight f ON f.id = s.flight_id
WHERE nc.snapshot_id = $1 AND f.user_id = $2
ORDER BY nc.id ASC;

-- name: SetDeleteReason :exec
SELECT set_config('app.delete_reason', $1::text, true);

-- name: DeleteSnapshotsByFlightID :execrows
DELETE FROM app.briefing_snapshot s
USING app.flight f
WHERE s.flight_id = f.id
  AND s.flight_id = $1
  AND f.user_id = $2;
