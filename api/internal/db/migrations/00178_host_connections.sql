-- +goose Up
-- One publishing-host connection. token_sealed is write-only ciphertext; the
-- API reports only that a key is saved.
CREATE TABLE IF NOT EXISTS host_connections (
    id           uuid PRIMARY KEY,
    kind         text NOT NULL CHECK (char_length(kind) BETWEEN 1 AND 40),
    label        text NOT NULL DEFAULT '' CHECK (char_length(label) <= 120),
    token_sealed bytea NOT NULL,
    account_id   text NOT NULL DEFAULT '' CHECK (char_length(account_id) <= 120),
    project      text NOT NULL DEFAULT '' CHECK (char_length(project) <= 120),
    production_branch text NOT NULL DEFAULT '' CHECK (char_length(production_branch) <= 120),
    project_id   text NOT NULL DEFAULT '' CHECK (char_length(project_id) <= 120),
    address      text NOT NULL DEFAULT '' CHECK (char_length(address) <= 500),
    team_id      text NOT NULL DEFAULT '' CHECK (char_length(team_id) <= 120),
    auto_publish boolean NOT NULL DEFAULT false,
    first_publish_done boolean NOT NULL DEFAULT false,
    enabled      boolean NOT NULL DEFAULT true,
    restored     boolean NOT NULL DEFAULT false,
    key_unreadable boolean NOT NULL DEFAULT false,
    last_published_at timestamptz,
    last_failed_at timestamptz,
    last_failure_reason text NOT NULL DEFAULT '',
    version      uuid NOT NULL DEFAULT gen_random_uuid(),
    created_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS host_connections_created_by ON host_connections (created_by);
CREATE UNIQUE INDEX IF NOT EXISTS host_connections_singleton ON host_connections ((true));

-- The connection a publish by hand was queued for. No foreign key: the worker
-- has to see that the connection is gone.
ALTER TABLE pending_publish_changes ADD COLUMN IF NOT EXISTS host_connection_id uuid;

-- +goose Down
ALTER TABLE pending_publish_changes DROP COLUMN IF EXISTS host_connection_id;
DROP TABLE IF EXISTS host_connections;
