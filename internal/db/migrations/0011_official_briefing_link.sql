-- +goose Up
ALTER TABLE app.settings ADD COLUMN official_briefing_url text;
ALTER TABLE app.settings
    ADD CONSTRAINT chk_settings_official_briefing_url CHECK (
        official_briefing_url LIKE 'https://%' AND octet_length(official_briefing_url) <= 2048
    );

-- +goose Down
ALTER TABLE app.settings DROP COLUMN official_briefing_url;
