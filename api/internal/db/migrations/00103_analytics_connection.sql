-- +goose Up
-- The analytics connection lives on the settings row Store.Public already reads,
-- so visitors get the script settings with no extra query. No credential column:
-- the provider API key stays in ANALYTICS_API_KEY. No foreign keys, so no indexes.
ALTER TABLE site_settings
    ADD COLUMN IF NOT EXISTS analytics_provider text,
    ADD COLUMN IF NOT EXISTS analytics_site_id text,
    ADD COLUMN IF NOT EXISTS analytics_show_home_card boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS analytics_show_home_card;
ALTER TABLE site_settings DROP COLUMN IF EXISTS analytics_site_id;
ALTER TABLE site_settings DROP COLUMN IF EXISTS analytics_provider;
