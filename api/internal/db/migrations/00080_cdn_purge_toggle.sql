-- +goose Up
-- Settings > Cache can turn CDN purging off without touching CDN_PURGE_*;
-- it stays on until an administrator turns it off. The connection test shares
-- the cache clear's state row for its once-a-minute cooldown.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS cdn_purge_enabled boolean NOT NULL DEFAULT true;
ALTER TABLE cache_clear_state ADD COLUMN IF NOT EXISTS cdn_tested_at timestamptz;

-- +goose Down
ALTER TABLE cache_clear_state DROP COLUMN IF EXISTS cdn_tested_at;
ALTER TABLE site_settings DROP COLUMN IF EXISTS cdn_purge_enabled;
