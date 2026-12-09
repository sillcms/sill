-- +goose Up
-- site_url: public address; empty means the SITE_URL the server started with.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS site_url text NOT NULL DEFAULT ''
    CHECK (char_length(site_url) <= 2048);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS maintenance_mode boolean NOT NULL DEFAULT false;
-- robots_txt: served verbatim at /robots.txt; empty keeps the renderer's generated file.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS robots_txt text NOT NULL DEFAULT ''
    CHECK (char_length(robots_txt) <= 10000);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS scheduled_publishing boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS scheduled_publishing;
ALTER TABLE site_settings DROP COLUMN IF EXISTS robots_txt;
ALTER TABLE site_settings DROP COLUMN IF EXISTS maintenance_mode;
ALTER TABLE site_settings DROP COLUMN IF EXISTS site_url;
