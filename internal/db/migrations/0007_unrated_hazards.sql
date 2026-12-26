-- +goose Up
ALTER TABLE app.not_checked_item
    DROP CONSTRAINT not_checked_item_reason_check,
    ADD CONSTRAINT chk_not_checked_item_reason CHECK (
        reason IN (
            'later_phase', 'missing', 'stale', 'unknown_group', 'not_yet_available', 'not_provided', 'not_rated'
        )
    );

-- deleting a registration looks for the settings which prefer it
CREATE INDEX idx_settings_preferred_registration_id
    ON app.settings (preferred_registration_id)
    WHERE preferred_registration_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS app.idx_settings_preferred_registration_id;

-- not valid, as stored briefings cannot be changed and may hold the newer reason
ALTER TABLE app.not_checked_item
    DROP CONSTRAINT IF EXISTS chk_not_checked_item_reason,
    ADD CONSTRAINT not_checked_item_reason_check CHECK (
        reason IN ('later_phase', 'missing', 'stale', 'unknown_group', 'not_yet_available', 'not_provided')
    ) NOT VALID;
