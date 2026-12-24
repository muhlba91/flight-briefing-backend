-- +goose Up
CREATE INDEX idx_session_expires_at ON app.session (expires_at);
GRANT DELETE ON app.session TO flight_briefing_app;

-- +goose Down
REVOKE DELETE ON app.session FROM flight_briefing_app;
DROP INDEX IF EXISTS app.idx_session_expires_at;
