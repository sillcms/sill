-- +goose Up
-- cache_hit_hours: front-door requests per hour, server process and cache lane,
-- by how the page cache answered. A process writes only its own rows and gets a
-- new instance_id on each start. Hours older than two days are merged into one
-- row per lane under the zero instance_id, and rows older than 35 days are
-- deleted.
CREATE TABLE IF NOT EXISTS cache_hit_hours (
    hour        timestamptz NOT NULL,
    instance_id uuid NOT NULL,
    lane        text NOT NULL CHECK (lane IN ('pages', 'queries', 'searches')),
    hits        bigint NOT NULL,
    misses      bigint NOT NULL,
    stale       bigint NOT NULL,
    bypass      bigint NOT NULL,
    PRIMARY KEY (hour, instance_id, lane)
);

-- +goose Down
DROP TABLE IF EXISTS cache_hit_hours;
