-- +goose Up
-- Each running API server refreshes its row; a restore refuses to start while
-- another server's row is fresh. A restore leaves this table alone, so the
-- rows stay those of the servers running now.
CREATE TABLE IF NOT EXISTS server_heartbeats (
    id         uuid PRIMARY KEY,
    hostname   text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS server_heartbeats;
