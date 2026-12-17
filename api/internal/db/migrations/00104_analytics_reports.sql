-- +goose Up
-- What the hourly analytics sync stores, so the admin reads reports from the
-- database and never waits on the provider. Every table is keyed by the
-- connected site id, so a changed connection never shows the old site's
-- numbers. No foreign keys, so no indexes beyond the primary keys.
CREATE TABLE IF NOT EXISTS analytics_daily (
    site_id   text NOT NULL,
    day       date NOT NULL,
    visitors  integer NOT NULL DEFAULT 0,
    pageviews integer NOT NULL DEFAULT 0,
    PRIMARY KEY (site_id, day)
);

CREATE TABLE IF NOT EXISTS analytics_top_pages (
    site_id  text NOT NULL,
    position integer NOT NULL,
    path     text NOT NULL,
    views    integer NOT NULL,
    PRIMARY KEY (site_id, position)
);

CREATE TABLE IF NOT EXISTS analytics_sync (
    site_id       text PRIMARY KEY,
    synced_at     timestamptz NOT NULL,
    last_visit_at timestamptz
);

-- The analytics connection revision: every save or disconnect of the analytics
-- settings adds one. A sync reads it before its provider calls and drops its
-- result when it changed, so a disconnect and reconnect of the same site still
-- discards the old run.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS analytics_revision bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS analytics_revision;
DROP TABLE IF EXISTS analytics_sync;
DROP TABLE IF EXISTS analytics_top_pages;
DROP TABLE IF EXISTS analytics_daily;
