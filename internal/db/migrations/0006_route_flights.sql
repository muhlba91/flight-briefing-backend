-- +goose Up
ALTER TABLE app.flight
    ADD COLUMN alternate_lat double precision
    CONSTRAINT chk_flight_alternate_lat CHECK (alternate_lat BETWEEN -90 AND 90),
    ADD COLUMN alternate_lon double precision
    CONSTRAINT chk_flight_alternate_lon CHECK (alternate_lon BETWEEN -180 AND 180),
    ADD COLUMN version_floor integer
    CONSTRAINT chk_flight_version_floor CHECK (version_floor > 0),
    ADD CONSTRAINT chk_flight_alternate_position CHECK ((alternate_lat IS NULL) = (alternate_lon IS NULL)),
    ADD CONSTRAINT chk_flight_alternate_route CHECK (
        route_id IS NOT NULL OR (alternate_icao IS NULL AND alternate_lat IS NULL)
    );

-- a route belongs to one flight, and deleting a route looks for its flight
CREATE UNIQUE INDEX uq_flight_route_id ON app.flight (route_id) WHERE route_id IS NOT NULL;

ALTER TABLE app.snapshot_input
    ADD COLUMN subject_role text
    CONSTRAINT chk_snapshot_input_subject_role
    CHECK (subject_role IN ('quick_check', 'departure', 'destination', 'alternate'));

ALTER TABLE app.not_checked_item
    ADD COLUMN subject text,
    ADD COLUMN subject_role text
    CONSTRAINT chk_not_checked_item_subject_role
    CHECK (subject_role IN ('quick_check', 'departure', 'destination', 'alternate')),
    ADD CONSTRAINT chk_not_checked_item_subject_pair CHECK ((subject IS NULL) = (subject_role IS NULL));

-- +goose Down
ALTER TABLE app.not_checked_item
    DROP CONSTRAINT IF EXISTS chk_not_checked_item_subject_pair,
    DROP COLUMN IF EXISTS subject_role,
    DROP COLUMN IF EXISTS subject;

ALTER TABLE app.snapshot_input DROP COLUMN IF EXISTS subject_role;

DROP INDEX IF EXISTS app.uq_flight_route_id;

ALTER TABLE app.flight
    DROP CONSTRAINT IF EXISTS chk_flight_alternate_route,
    DROP CONSTRAINT IF EXISTS chk_flight_alternate_position,
    DROP COLUMN IF EXISTS version_floor,
    DROP COLUMN IF EXISTS alternate_lon,
    DROP COLUMN IF EXISTS alternate_lat;
