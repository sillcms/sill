-- +goose Up
-- Set when an administrator hides the first-run setup checklist for the site.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS setup_dismissed_at timestamptz;

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS setup_dismissed_at;
