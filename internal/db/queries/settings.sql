-- name: EnsureSettings :one
INSERT INTO app.settings (user_id)
VALUES ($1)
ON CONFLICT (user_id) DO UPDATE
SET user_id = EXCLUDED.user_id
RETURNING
    user_id,
    display_name,
    units,
    time_display,
    theme,
    etd_default_rule,
    preferred_registration_id,
    etd_before_min_default,
    etd_after_min_default,
    updated_at;

-- name: EnsureSettingsIfMissing :exec
INSERT INTO app.settings (user_id)
VALUES ($1)
ON CONFLICT (user_id) DO NOTHING;

-- name: GetSettings :one
SELECT
    user_id,
    display_name,
    units,
    time_display,
    theme,
    etd_default_rule,
    preferred_registration_id,
    etd_before_min_default,
    etd_after_min_default,
    updated_at
FROM app.settings
WHERE user_id = $1;

-- name: GetSettingsForUpdate :one
SELECT
    user_id,
    display_name,
    units,
    time_display,
    theme,
    etd_default_rule,
    preferred_registration_id,
    etd_before_min_default,
    etd_after_min_default,
    updated_at
FROM app.settings
WHERE user_id = $1
FOR NO KEY UPDATE;

-- name: UpdateSettings :one
UPDATE app.settings
SET display_name = $2,
    units = $3,
    time_display = $4,
    theme = $5,
    etd_default_rule = $6,
    preferred_registration_id = $7,
    etd_before_min_default = $8,
    etd_after_min_default = $9,
    updated_at = now()
WHERE user_id = $1
RETURNING
    user_id,
    display_name,
    units,
    time_display,
    theme,
    etd_default_rule,
    preferred_registration_id,
    etd_before_min_default,
    etd_after_min_default,
    updated_at;

-- name: ListStationPins :many
SELECT id, user_id, aerodrome_icao, station_icao, role, note
FROM app.station_pin
WHERE user_id = $1
  AND (sqlc.narg('aerodrome_icao')::text IS NULL OR aerodrome_icao = sqlc.narg('aerodrome_icao'))
ORDER BY aerodrome_icao, role, station_icao;

-- name: CopyDefaultStationPinsForUser :exec
INSERT INTO app.station_pin (id, user_id, aerodrome_icao, station_icao, role, note)
SELECT uuidv7(), $1, d.aerodrome_icao, d.station_icao, d.role, d.note
FROM reference.default_station_pin d
JOIN reference.source_manifest m ON m.current_version_id = d.version_id
WHERE m.source = 'seed'
ON CONFLICT (user_id, aerodrome_icao, station_icao) DO NOTHING;
