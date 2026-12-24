-- +goose Up
CREATE INDEX idx_briefing_job_user_enqueued ON app.briefing_job (user_id, enqueued_at DESC, id DESC);
DROP INDEX app.idx_briefing_job_user;

CREATE INDEX idx_briefing_job_flight_enqueued
    ON app.briefing_job (flight_id, enqueued_at DESC, id DESC)
    INCLUDE (state, user_id);
DROP INDEX app.idx_briefing_job_flight;

CREATE INDEX idx_flight_user_etd ON app.flight (user_id, etd_utc DESC, created_at DESC, id DESC);

ALTER TABLE app.briefing_job
    ADD CONSTRAINT chk_briefing_job_error_code CHECK ((state = 'failed') = (error_code IS NOT NULL));

-- +goose Down
ALTER TABLE app.briefing_job DROP CONSTRAINT IF EXISTS chk_briefing_job_error_code;

DROP INDEX IF EXISTS app.idx_flight_user_etd;

CREATE INDEX idx_briefing_job_flight ON app.briefing_job (flight_id);
DROP INDEX IF EXISTS app.idx_briefing_job_flight_enqueued;

CREATE INDEX idx_briefing_job_user ON app.briefing_job (user_id);
DROP INDEX IF EXISTS app.idx_briefing_job_user_enqueued;
