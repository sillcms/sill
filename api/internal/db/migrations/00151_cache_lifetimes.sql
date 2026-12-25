-- +goose Up
-- cache_lifetime_seconds: how long each kind of public response stays fresh. A
-- missing kind follows PAGE_CACHE_TTL or the server's default, so existing
-- sites need no backfill.
ALTER TABLE site_settings
    ADD COLUMN IF NOT EXISTS cache_lifetime_seconds jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(cache_lifetime_seconds) = 'object');

-- +goose Down
ALTER TABLE site_settings
    DROP COLUMN IF EXISTS cache_lifetime_seconds;
