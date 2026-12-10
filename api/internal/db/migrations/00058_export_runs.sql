-- +goose Up
CREATE TABLE IF NOT EXISTS export_runs (
    id          uuid PRIMARY KEY,
    format      text NOT NULL CHECK (format IN ('json', 'wxr')),
    filters     jsonb NOT NULL DEFAULT '{}',
    status      text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    total       integer NOT NULL DEFAULT 0,
    counts      jsonb NOT NULL DEFAULT '{}',
    progress    integer NOT NULL DEFAULT 0,
    file_key    text NOT NULL DEFAULT '',
    size_bytes  bigint NOT NULL DEFAULT 0,
    error       text NOT NULL DEFAULT '',
    created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    started_at  timestamptz,
    finished_at timestamptz,
    expires_at  timestamptz
);

CREATE INDEX IF NOT EXISTS export_runs_created_idx ON export_runs (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS export_runs_created_by_idx ON export_runs (created_by);
CREATE INDEX IF NOT EXISTS export_runs_expires_idx ON export_runs (expires_at) WHERE file_key <> '';

-- +goose Down
DROP TABLE IF EXISTS export_runs;
