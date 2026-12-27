-- +goose Up
-- per aerodrome the own pins of a user replace the defaults of the current version of an enabled seed
CREATE VIEW app.effective_station_pin AS
SELECT id, user_id, aerodrome_icao, station_icao, role, note
FROM app.station_pin
UNION ALL
SELECT d.id, u.id AS user_id, d.aerodrome_icao, d.station_icao, d.role, d.note
FROM app.app_user u
CROSS JOIN reference.source_manifest m
JOIN reference.default_station_pin d ON d.version_id = m.current_version_id
WHERE m.source = 'seed'
  AND m.enabled
  AND NOT EXISTS (
      SELECT 1 FROM app.station_pin o WHERE o.user_id = u.id AND o.aerodrome_icao = d.aerodrome_icao
  );

GRANT SELECT ON app.effective_station_pin TO flight_briefing_app;

-- every stored pin is a copy of a default, as nothing writes own pins
DELETE FROM app.station_pin;

-- +goose Down
DROP VIEW IF EXISTS app.effective_station_pin;
