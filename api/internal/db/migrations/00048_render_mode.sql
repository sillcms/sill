-- +goose Up
-- render_mode: NULL follows the server's SITE_RENDER_MODE.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS render_mode text
    CHECK (render_mode IN ('live', 'static'));

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS render_mode;
