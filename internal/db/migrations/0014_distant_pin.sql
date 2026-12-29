-- +goose Up
ALTER TABLE app.snapshot_input DROP CONSTRAINT snapshot_input_station_category_check;
ALTER TABLE app.snapshot_input ADD CONSTRAINT snapshot_input_station_category_check CHECK (
    station_category IS NULL OR station_category IN ('own', 'reference', 'distant_proxy', 'distant_pin')
);

-- +goose Down
-- snapshots are immutable, so rows which hold 'distant_pin' stay
ALTER TABLE app.snapshot_input DROP CONSTRAINT IF EXISTS snapshot_input_station_category_check;
ALTER TABLE app.snapshot_input ADD CONSTRAINT snapshot_input_station_category_check CHECK (
    station_category IS NULL OR station_category IN ('own', 'reference', 'distant_proxy')
) NOT VALID;
