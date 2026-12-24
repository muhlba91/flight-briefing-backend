-- +goose Up
ALTER TABLE app.flight
    ADD COLUMN description text
    CONSTRAINT chk_flight_description CHECK (char_length(description) BETWEEN 1 AND 500);

ALTER TABLE app.finding
    ADD COLUMN subject_role text
    CONSTRAINT chk_finding_subject_role
    CHECK (subject_role IN ('quick_check', 'departure', 'destination', 'alternate'));

CREATE INDEX idx_session_expires_at ON app.session (expires_at);
GRANT DELETE ON app.session TO flight_briefing_app;

-- +goose Down
REVOKE DELETE ON app.session FROM flight_briefing_app;
DROP INDEX IF EXISTS app.idx_session_expires_at;

ALTER TABLE app.finding DROP COLUMN IF EXISTS subject_role;

ALTER TABLE app.flight DROP COLUMN IF EXISTS description;
