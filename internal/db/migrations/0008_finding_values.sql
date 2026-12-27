-- +goose Up
-- not valid, as stored briefings cannot be changed; notes have no rating (chk_finding_kind_rating)
ALTER TABLE app.finding
    ADD CONSTRAINT chk_finding_values CHECK (
        CASE
            WHEN rating IS NULL OR rating IN ('green', 'red', 'unknown') THEN sub_type IS NULL AND NOT exceeds_red
            WHEN rating = 'amber' THEN sub_type IS DISTINCT FROM 'judgement'
            ELSE sub_type IS NOT NULL AND (sub_type = 'judgement' OR NOT exceeds_red)
        END
    ) NOT VALID;

-- +goose Down
ALTER TABLE app.finding DROP CONSTRAINT IF EXISTS chk_finding_values;
