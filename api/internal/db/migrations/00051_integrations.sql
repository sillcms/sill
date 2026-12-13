-- +goose Up
-- One row per provider whose connection has been checked; a provider without
-- a row is not connected. Credentials live in each connector's own table.
CREATE TABLE IF NOT EXISTS integrations (
    provider        text PRIMARY KEY,
    status          text NOT NULL CHECK (status IN ('connected', 'attention', 'not_connected')),
    summary         text NOT NULL DEFAULT '',
    last_checked_at timestamptz,
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS integrations;
