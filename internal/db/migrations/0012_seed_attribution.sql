-- +goose Up
ALTER TABLE reference.reference_version ADD COLUMN attribution_name text;
ALTER TABLE reference.reference_version ADD COLUMN attribution_url text;
ALTER TABLE reference.reference_version
    ADD CONSTRAINT chk_reference_version_attribution CHECK (
        (attribution_name IS NULL) = (attribution_url IS NULL)
    );

-- +goose Down
ALTER TABLE reference.reference_version DROP COLUMN attribution_name;
ALTER TABLE reference.reference_version DROP COLUMN attribution_url;
