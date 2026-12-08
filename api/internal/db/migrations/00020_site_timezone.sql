-- +goose Up
-- IANA zone name the admin shows and schedules times in; validated by the API.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS timezone text NOT NULL DEFAULT 'UTC'
    CHECK (char_length(timezone) BETWEEN 1 AND 64);

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS timezone;
