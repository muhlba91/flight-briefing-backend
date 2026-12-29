-- name: CreateImport :one
INSERT INTO app.import (id, user_id, kind, format_version, file_sha256, result, messages)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, user_id, kind, format_version, file_sha256, result, messages, imported_at;

-- name: GetLatestPilotProfileRevision :one
SELECT id, user_id, rev_no, data, data_hash, import_id, created_at
FROM app.pilot_profile_revision
WHERE user_id = $1
ORDER BY rev_no DESC
LIMIT 1;

-- name: CreatePilotProfileRevision :one
INSERT INTO app.pilot_profile_revision (id, user_id, rev_no, data, data_hash, import_id)
VALUES (
    $1,
    $2,
    COALESCE((SELECT max(p.rev_no) FROM app.pilot_profile_revision p WHERE p.user_id = $2), 0) + 1,
    $3,
    $4,
    $5
)
RETURNING id, user_id, rev_no, data, data_hash, import_id, created_at;

-- name: GetLatestPersonalMinimaRevisions :many
SELECT id, user_id, rev_no, data, data_hash, import_id, created_at
FROM app.personal_minima_revision
WHERE user_id = $1
ORDER BY rev_no DESC
LIMIT 2;

-- name: CreatePersonalMinimaRevision :one
INSERT INTO app.personal_minima_revision (id, user_id, rev_no, data, data_hash, import_id)
VALUES (
    $1,
    $2,
    COALESCE((SELECT max(m.rev_no) FROM app.personal_minima_revision m WHERE m.user_id = $2), 0) + 1,
    $3,
    $4,
    $5
)
RETURNING id, user_id, rev_no, data, data_hash, import_id, created_at;

-- name: ListAircraftTypes :many
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE user_id = $1 AND deleted_at IS NULL
ORDER BY code;

-- name: GetAircraftTypeByID :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: GetAircraftTypeByIDForUpdate :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
FOR UPDATE;

-- name: GetAircraftTypeByIDForNoKeyUpdate :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- name: GetAircraftTypeByIDForShare :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
FOR SHARE;

-- name: GetAircraftTypeByCode :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE code = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: GetAircraftTypeByCodeForShare :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE code = $1 AND user_id = $2 AND deleted_at IS NULL
FOR SHARE;

-- name: GetAircraftTypeByCodeForNoKeyUpdate :one
SELECT id, user_id, code, name, created_at
FROM app.aircraft_type
WHERE code = $1 AND user_id = $2 AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- name: CreateAircraftType :one
INSERT INTO app.aircraft_type (id, user_id, code, name)
VALUES ($1, $2, $3, $4)
RETURNING id, user_id, code, name, created_at;

-- name: UpdateAircraftType :one
UPDATE app.aircraft_type
SET code = $3, name = $4
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
RETURNING id, user_id, code, name, created_at;

-- name: SoftDeleteAircraftType :execrows
UPDATE app.aircraft_type
SET deleted_at = now()
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: HardDeleteAircraftType :execrows
DELETE FROM app.aircraft_type
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: ListActiveRegistrationsByType :many
SELECT registration
FROM app.registration
WHERE type_id = $1 AND user_id = $2 AND deleted_at IS NULL
ORDER BY registration;

-- name: CountAllRegistrationsByType :one
SELECT count(*)
FROM app.registration
WHERE type_id = $1 AND user_id = $2;

-- name: CountFlightsByAircraftType :one
SELECT count(*)
FROM app.flight f
JOIN app.registration r ON r.id = f.registration_id
WHERE f.user_id = $1 AND r.type_id = $2;

-- name: GetActiveTypeLatestData :many
SELECT latest_tr.data
FROM app.aircraft_type t
JOIN LATERAL (
    SELECT tr.data
    FROM app.aircraft_type_revision tr
    WHERE tr.type_id = t.id
    ORDER BY tr.rev_no DESC
    LIMIT 1
) latest_tr ON true
WHERE t.user_id = $1 AND t.deleted_at IS NULL;

-- name: ListAircraftTypeRevisionsAsc :many
SELECT r.status, r.data
FROM app.aircraft_type_revision r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.type_id = $1 AND t.user_id = $2 AND t.deleted_at IS NULL
ORDER BY r.rev_no ASC;

-- name: GetLatestAircraftTypeRevisions :many
SELECT r.id, r.type_id, r.rev_no, r.code, r.name, r.data, r.data_hash, r.import_id, r.status, r.confirmed_at, r.created_at
FROM app.aircraft_type_revision r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.type_id = $1 AND t.user_id = $2 AND t.deleted_at IS NULL
ORDER BY r.rev_no DESC
LIMIT 2;

-- name: GetLatestAircraftTypeRevisionIncludingDeleted :one
SELECT r.id, r.type_id, r.rev_no, r.code, r.name, r.data, r.data_hash, r.import_id, r.status, r.confirmed_at, r.created_at
FROM app.aircraft_type_revision r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.type_id = $1 AND t.user_id = $2
ORDER BY r.rev_no DESC
LIMIT 1;

-- name: GetLastConfirmedAircraftTypeRevision :one
SELECT r.id, r.type_id, r.rev_no, r.code, r.name, r.data, r.data_hash, r.import_id, r.status, r.confirmed_at, r.created_at
FROM app.aircraft_type_revision r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.type_id = $1 AND t.user_id = $2 AND t.deleted_at IS NULL AND r.status = 'confirmed'
ORDER BY r.rev_no DESC
LIMIT 1;

-- name: CreateAircraftTypeRevision :one
INSERT INTO app.aircraft_type_revision (id, type_id, rev_no, code, name, data, data_hash, import_id, status, confirmed_at)
VALUES (
    $1,
    $2,
    COALESCE((SELECT max(r.rev_no) FROM app.aircraft_type_revision r WHERE r.type_id = $2), 0) + 1,
    $3,
    $4,
    $5,
    $6,
    $7,
    'unverified',
    NULL
)
RETURNING id, type_id, rev_no, code, name, data, data_hash, import_id, status, confirmed_at, created_at;

-- name: ConfirmAircraftTypeRevisionByRev :one
UPDATE app.aircraft_type_revision r
SET status = 'confirmed',
    confirmed_at = now()
FROM app.aircraft_type t
WHERE r.type_id = t.id
  AND t.id = $1
  AND t.user_id = $2
  AND t.deleted_at IS NULL
  AND r.rev_no = $3
  AND r.status = 'unverified'
  AND r.rev_no = (SELECT max(r2.rev_no) FROM app.aircraft_type_revision r2 WHERE r2.type_id = t.id)
RETURNING r.id, r.type_id, r.rev_no, r.code, r.name, r.data, r.data_hash, r.import_id, r.status, r.confirmed_at, r.created_at;

-- name: ListRegistrations :many
SELECT
    r.id,
    r.user_id,
    r.registration,
    r.type_id,
    r.active,
    r.created_at,
    t.code AS type_code,
    t.name AS type_name
FROM app.registration r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.user_id = $1 AND r.deleted_at IS NULL AND t.deleted_at IS NULL
ORDER BY r.active DESC, r.registration;

-- name: GetRegistrationByID :one
SELECT
    r.id,
    r.user_id,
    r.registration,
    r.type_id,
    r.active,
    r.created_at,
    t.code AS type_code,
    t.name AS type_name
FROM app.registration r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.id = $1 AND r.user_id = $2 AND r.deleted_at IS NULL AND t.deleted_at IS NULL;

-- name: GetRegistrationPerfOptions :one
SELECT preferred_perf_options
FROM app.registration
WHERE id = $1 AND user_id = $2;

-- name: SetRegistrationPerfOptions :exec
UPDATE app.registration
SET preferred_perf_options = sqlc.narg('preferred_perf_options')
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: ListPreferredPerfOptionsByType :many
SELECT id, registration, preferred_perf_options
FROM app.registration
WHERE type_id = $1 AND user_id = $2 AND deleted_at IS NULL AND preferred_perf_options IS NOT NULL
ORDER BY registration;

-- name: GetRegistrationByIDForUpdate :one
SELECT id, user_id, registration, type_id, active, created_at
FROM app.registration
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
FOR UPDATE;

-- name: GetRegistrationByIDForNoKeyUpdate :one
SELECT id, user_id, registration, type_id, active, created_at
FROM app.registration
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- name: GetRegistrationByIDForKeyShare :one
SELECT r.id, r.user_id, r.registration, r.type_id, r.active, r.created_at
FROM app.registration r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.id = $1 AND r.user_id = $2 AND r.deleted_at IS NULL AND t.deleted_at IS NULL
FOR KEY SHARE OF r;

-- name: GetRegistrationByRegForNoKeyUpdate :one
SELECT id, user_id, registration, type_id, active, created_at
FROM app.registration
WHERE registration = $1 AND user_id = $2 AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- name: GetRegistrationByIDIncludingDeleted :one
SELECT
    r.id,
    r.user_id,
    r.registration,
    r.type_id,
    r.active,
    r.created_at,
    r.deleted_at,
    t.code AS type_code,
    t.name AS type_name,
    t.deleted_at AS type_deleted_at
FROM app.registration r
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE r.id = $1 AND r.user_id = $2;

-- name: CreateRegistration :one
INSERT INTO app.registration (id, user_id, registration, type_id, active)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, user_id, registration, type_id, active, created_at;

-- name: UpdateRegistration :one
UPDATE app.registration
SET registration = $3,
    type_id = $4,
    active = $5
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
RETURNING id, user_id, registration, type_id, active, created_at;

-- name: SoftDeleteRegistration :execrows
UPDATE app.registration
SET deleted_at = now()
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: HardDeleteRegistration :execrows
DELETE FROM app.registration
WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL;

-- name: ClearPreferredRegistrationIfMatches :exec
UPDATE app.settings
SET preferred_registration_id = NULL,
    updated_at = now()
WHERE user_id = $1 AND preferred_registration_id = $2;

-- name: CountFlightsByRegistration :one
SELECT count(*)
FROM app.flight
WHERE user_id = $1 AND registration_id = $2;

-- name: GetLastUsedActiveRegistration :one
SELECT f.registration_id
FROM app.flight f
JOIN app.registration r ON r.id = f.registration_id
JOIN app.aircraft_type t ON t.id = r.type_id
WHERE f.user_id = $1
  AND f.registration_id IS NOT NULL
  AND r.active = true
  AND r.deleted_at IS NULL
  AND t.deleted_at IS NULL
ORDER BY f.created_at DESC, f.id DESC
LIMIT 1;

-- name: GetLatestRegistrationRevisions :many
SELECT rr.id, rr.registration_id, rr.rev_no, rr.registration, rr.type_id, rr.type_code, rr.active, rr.data, rr.data_hash, rr.import_id, rr.status, rr.confirmed_at, rr.created_at
FROM app.registration_revision rr
JOIN app.registration r ON r.id = rr.registration_id
WHERE rr.registration_id = $1 AND r.user_id = $2 AND r.deleted_at IS NULL
ORDER BY rr.rev_no DESC
LIMIT 2;

-- name: GetLatestRegistrationRevisionIncludingDeleted :one
SELECT rr.id, rr.registration_id, rr.rev_no, rr.registration, rr.type_id, rr.type_code, rr.active, rr.data, rr.data_hash, rr.import_id, rr.status, rr.confirmed_at, rr.created_at
FROM app.registration_revision rr
JOIN app.registration r ON r.id = rr.registration_id
WHERE rr.registration_id = $1 AND r.user_id = $2
ORDER BY rr.rev_no DESC
LIMIT 1;

-- name: GetLastConfirmedRegistrationRevision :one
SELECT rr.id, rr.registration_id, rr.rev_no, rr.registration, rr.type_id, rr.type_code, rr.active, rr.data, rr.data_hash, rr.import_id, rr.status, rr.confirmed_at, rr.created_at
FROM app.registration_revision rr
JOIN app.registration r ON r.id = rr.registration_id
WHERE rr.registration_id = $1 AND r.user_id = $2 AND r.deleted_at IS NULL AND rr.status = 'confirmed'
ORDER BY rr.rev_no DESC
LIMIT 1;

-- name: CreateRegistrationRevision :one
INSERT INTO app.registration_revision (id, registration_id, rev_no, registration, type_id, type_code, active, data, data_hash, import_id, status, confirmed_at)
VALUES (
    $1,
    $2,
    COALESCE((SELECT max(rr.rev_no) FROM app.registration_revision rr WHERE rr.registration_id = $2), 0) + 1,
    $3,
    $4,
    $5,
    $6,
    $7,
    $8,
    $9,
    'unverified',
    NULL
)
RETURNING id, registration_id, rev_no, registration, type_id, type_code, active, data, data_hash, import_id, status, confirmed_at, created_at;

-- name: ConfirmRegistrationRevisionByRev :one
UPDATE app.registration_revision rr
SET status = 'confirmed',
    confirmed_at = now()
FROM app.registration r
WHERE rr.registration_id = r.id
  AND r.id = $1
  AND r.user_id = $2
  AND r.deleted_at IS NULL
  AND rr.rev_no = $3
  AND rr.status = 'unverified'
  AND rr.rev_no = (SELECT max(rr2.rev_no) FROM app.registration_revision rr2 WHERE rr2.registration_id = r.id)
RETURNING rr.id, rr.registration_id, rr.rev_no, rr.registration, rr.type_id, rr.type_code, rr.active, rr.data, rr.data_hash, rr.import_id, rr.status, rr.confirmed_at, rr.created_at;

-- name: HasUnverifiedAircraft :one
SELECT (
    EXISTS (
        SELECT 1
        FROM app.aircraft_type t
        JOIN LATERAL (
            SELECT tr.status
            FROM app.aircraft_type_revision tr
            WHERE tr.type_id = t.id
            ORDER BY tr.rev_no DESC
            LIMIT 1
        ) latest_tr ON true
        WHERE t.user_id = $1 AND t.deleted_at IS NULL AND latest_tr.status = 'unverified'
    )
    OR EXISTS (
        SELECT 1
        FROM app.registration r
        JOIN app.aircraft_type t ON t.id = r.type_id
        JOIN LATERAL (
            SELECT rr.status
            FROM app.registration_revision rr
            WHERE rr.registration_id = r.id
            ORDER BY rr.rev_no DESC
            LIMIT 1
        ) latest_rr ON true
        WHERE r.user_id = $1
          AND r.active = true
          AND r.deleted_at IS NULL
          AND t.deleted_at IS NULL
          AND latest_rr.status = 'unverified'
    )
)::boolean AS has_unverified;
