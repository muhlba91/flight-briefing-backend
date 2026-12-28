-- +goose Up
ALTER TABLE app.briefing_job DROP CONSTRAINT briefing_job_error_code_check;
ALTER TABLE app.briefing_job
    ADD CONSTRAINT briefing_job_error_code_check CHECK (error_code IS NULL OR error_code IN (
        'aerodrome_not_found', 'inputs_changed', 'internal_error', 'lease_expired', 'weather_unavailable',
        'worker_shutdown'
    ));

-- only the delete of a flight or route removes these rows, by cascade
REVOKE DELETE ON
    app.snapshot_input,
    app.snapshot_reference,
    app.finding,
    app.not_checked_item
FROM flight_briefing_app;
REVOKE UPDATE, DELETE ON app.route_waypoint FROM flight_briefing_app;

-- +goose Down
GRANT UPDATE, DELETE ON app.route_waypoint TO flight_briefing_app;
GRANT DELETE ON
    app.snapshot_input,
    app.snapshot_reference,
    app.finding,
    app.not_checked_item
TO flight_briefing_app;

UPDATE app.briefing_job SET error_code = 'internal_error' WHERE error_code = 'weather_unavailable';
ALTER TABLE app.briefing_job DROP CONSTRAINT IF EXISTS briefing_job_error_code_check;
ALTER TABLE app.briefing_job
    ADD CONSTRAINT briefing_job_error_code_check CHECK (error_code IS NULL OR error_code IN (
        'aerodrome_not_found', 'inputs_changed', 'internal_error', 'lease_expired', 'worker_shutdown'
    ));
