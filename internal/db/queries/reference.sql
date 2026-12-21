-- name: GetSourceManifestWithVersion :one
SELECT
    m.source,
    m.enabled,
    m.mode,
    m.status,
    m.current_version_id,
    m.edition,
    m.last_ok_at,
    m.sha256,
    m.error,
    v.valid_from,
    v.valid_to,
    v.hash AS version_hash,
    v.fetched_at
FROM reference.source_manifest m
LEFT JOIN reference.reference_version v ON v.id = m.current_version_id
WHERE m.source = $1;

-- name: ListCurrentSeedAerodromes :many
SELECT
    a.id,
    a.version_id,
    a.icao,
    a.name,
    a.country,
    a.ad_category,
    a.lat,
    a.lon,
    a.elevation_ft,
    a.mag_var_deg,
    a.mag_var_year,
    a.primary_freq_mhz,
    a.primary_ats_callsign,
    a.ats_remarks,
    a.fuel_grades,
    a.chart_ref,
    a.own_metar,
    a.own_taf
FROM reference.aerodrome a
JOIN reference.source_manifest m ON m.current_version_id = a.version_id
WHERE m.source = 'seed'
  AND (
      sqlc.narg('q')::text IS NULL
      OR a.icao ILIKE '%' || sqlc.narg('q') || '%'
      OR a.name ILIKE '%' || sqlc.narg('q') || '%'
  )
ORDER BY a.icao;

-- name: GetCurrentSeedAerodromeByICAO :one
SELECT
    a.id,
    a.version_id,
    a.icao,
    a.name,
    a.country,
    a.ad_category,
    a.lat,
    a.lon,
    a.elevation_ft,
    a.mag_var_deg,
    a.mag_var_year,
    a.primary_freq_mhz,
    a.primary_ats_callsign,
    a.ats_remarks,
    a.fuel_grades,
    a.chart_ref,
    a.own_metar,
    a.own_taf
FROM reference.aerodrome a
JOIN reference.source_manifest m ON m.current_version_id = a.version_id
WHERE m.source = 'seed' AND a.icao = $1;

-- name: ListRunwaysByAerodromeID :many
SELECT
    id,
    aerodrome_id,
    designator,
    status,
    usage,
    true_heading,
    heading_source,
    length_m,
    width_m,
    surface,
    displaced_threshold_m,
    threshold_elevation_ft,
    has_declared_distances,
    declared_distances_m,
    remarks
FROM reference.runway
WHERE aerodrome_id = $1
ORDER BY designator, usage;

-- name: ListPinnedStationsForAerodrome :many
SELECT
    p.aerodrome_icao,
    p.station_icao,
    p.role,
    p.note,
    s.name,
    s.country,
    s.lat,
    s.lon,
    s.elevation_ft,
    s.reports,
    s.hours,
    s.taf_validity_h
FROM app.station_pin p
JOIN reference.source_manifest m ON m.source = 'seed'
JOIN reference.station s ON s.version_id = m.current_version_id AND s.icao = p.station_icao
WHERE p.user_id = $1 AND p.aerodrome_icao = $2
ORDER BY p.role, p.station_icao;

-- name: GetCurrentSeedVersion :one
SELECT
    m.source,
    m.enabled,
    m.status,
    m.current_version_id,
    m.edition,
    v.valid_from,
    v.valid_to,
    v.hash,
    v.fetched_at
FROM reference.source_manifest m
LEFT JOIN reference.reference_version v ON v.id = m.current_version_id
WHERE m.source = 'seed';

-- name: ListCurrentSeedStations :many
SELECT
    s.id,
    s.version_id,
    s.icao,
    s.name,
    s.country,
    s.lat,
    s.lon,
    s.elevation_ft,
    s.reports,
    s.hours,
    s.taf_validity_h
FROM reference.station s
JOIN reference.source_manifest m ON m.current_version_id = s.version_id
WHERE m.source = 'seed'
ORDER BY s.icao;

-- name: CountCurrentSeedRows :one
SELECT
    (SELECT count(*) FROM reference.aerodrome a WHERE a.version_id = m.current_version_id) AS aerodrome_count,
    (SELECT count(*) FROM reference.runway r JOIN reference.aerodrome a ON a.id = r.aerodrome_id WHERE a.version_id = m.current_version_id) AS runway_count,
    (SELECT count(*) FROM reference.station s WHERE s.version_id = m.current_version_id) AS station_count,
    (SELECT count(*) FROM reference.default_station_pin d WHERE d.version_id = m.current_version_id) AS default_pin_count
FROM reference.source_manifest m
WHERE m.source = 'seed';

-- name: AcquireSeedAdvisoryLockShared :exec
SELECT pg_advisory_xact_lock_shared($1::bigint);

-- name: GetSeedAerodromeByVersionAndICAO :one
SELECT
    id,
    version_id,
    icao,
    name,
    country,
    ad_category,
    lat,
    lon,
    elevation_ft,
    mag_var_deg,
    mag_var_year,
    primary_freq_mhz,
    primary_ats_callsign,
    ats_remarks,
    fuel_grades,
    chart_ref,
    own_metar,
    own_taf
FROM reference.aerodrome
WHERE version_id = $1 AND icao = $2;

-- name: ListSeedStationsByVersion :many
SELECT
    id,
    version_id,
    icao,
    name,
    country,
    lat,
    lon,
    elevation_ft,
    reports,
    hours,
    taf_validity_h
FROM reference.station
WHERE version_id = $1
ORDER BY icao;

-- name: GetCurrentSeedStateForVerification :one
SELECT
    sm.enabled,
    sm.status,
    sm.current_version_id,
    rv.edition,
    rv.hash,
    rv.valid_from,
    rv.valid_to
FROM reference.source_manifest sm
LEFT JOIN reference.reference_version rv ON rv.id = sm.current_version_id
WHERE sm.source = 'seed';
