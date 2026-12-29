-- +goose Up
-- a check passes on null, so COALESCE rejects an object without the two fields
ALTER TABLE app.registration ADD COLUMN preferred_perf_options jsonb
    CONSTRAINT chk_registration_preferred_perf_options CHECK (
        preferred_perf_options IS NULL
        OR COALESCE(
            jsonb_typeof(preferred_perf_options -> 'options') = 'array'
            AND jsonb_typeof(preferred_perf_options -> 'default') = 'string', false
        )
    );
ALTER TABLE app.flight ADD COLUMN perf_options jsonb
    CONSTRAINT chk_flight_perf_options CHECK (
        perf_options IS NULL
        OR perf_options = 'null'::jsonb
        OR COALESCE(
            jsonb_typeof(perf_options -> 'options') = 'array'
            AND jsonb_typeof(perf_options -> 'default') = 'string', false
        )
    );
-- a quick check has the JSON null or nothing
ALTER TABLE app.flight ADD CONSTRAINT chk_flight_perf_options_route
    CHECK (route_id IS NOT NULL OR perf_options IS NULL OR perf_options = 'null'::jsonb);

-- +goose Down
ALTER TABLE app.registration DROP COLUMN preferred_perf_options;
ALTER TABLE app.flight DROP COLUMN perf_options;
