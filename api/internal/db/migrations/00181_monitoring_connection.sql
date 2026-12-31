-- +goose Up
CREATE TABLE IF NOT EXISTS monitoring_connections (
    id uuid PRIMARY KEY,
    label text NOT NULL CHECK (char_length(label) <= 120),
    address text NOT NULL CHECK (char_length(address) <= 500),
    header_name text NOT NULL CHECK (char_length(header_name) <= 120),
    key_sealed bytea NOT NULL,
    logs boolean NOT NULL,
    metrics boolean NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    restored boolean NOT NULL DEFAULT false,
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (logs OR metrics)
);

CREATE UNIQUE INDEX IF NOT EXISTS monitoring_connections_singleton ON monitoring_connections ((true));
CREATE INDEX IF NOT EXISTS monitoring_connections_created_by ON monitoring_connections (created_by);

-- +goose Down
DROP TABLE IF EXISTS monitoring_connections;
