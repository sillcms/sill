-- +goose Up
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS site_icon_id uuid REFERENCES media (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS site_settings_site_icon ON site_settings (site_icon_id);

-- +goose Down
DROP INDEX IF EXISTS site_settings_site_icon;
ALTER TABLE site_settings DROP COLUMN IF EXISTS site_icon_id;
