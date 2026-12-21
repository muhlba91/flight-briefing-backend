-- +goose Up
ALTER TABLE app.finding ALTER COLUMN rating DROP NOT NULL;

ALTER TABLE app.finding
    ADD CONSTRAINT chk_finding_kind_rating
    CHECK ((kind = 'check' AND rating IS NOT NULL) OR (kind = 'note' AND rating IS NULL));

ALTER TABLE app.flight
    ADD CONSTRAINT chk_flight_etd_window
    CHECK (
        (etd_before_min IS NULL OR (etd_before_min >= 0 AND etd_before_min <= 1440))
        AND (etd_after_min IS NULL OR (etd_after_min >= 0 AND etd_after_min <= 1440))
    );

CREATE INDEX idx_snapshot_reference_ref_id
    ON app.snapshot_reference (ref_id)
    WHERE kind = 'reference' AND ref_id IS NOT NULL;

CREATE INDEX idx_flight_briefed_snapshot_id
    ON app.flight (briefed_snapshot_id)
    WHERE briefed_snapshot_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS app.idx_flight_briefed_snapshot_id;
DROP INDEX IF EXISTS app.idx_snapshot_reference_ref_id;

ALTER TABLE app.flight
    DROP CONSTRAINT IF EXISTS chk_flight_etd_window;

ALTER TABLE app.finding
    DROP CONSTRAINT IF EXISTS chk_finding_kind_rating;

ALTER TABLE app.finding ALTER COLUMN rating SET NOT NULL;
