-- +goose Up
-- Notes on voice and context for the people who write entries. Only the admin
-- API reads it.
ALTER TABLE site_settings
    ADD COLUMN IF NOT EXISTS writing_brief text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE site_settings
    DROP COLUMN IF EXISTS writing_brief;
