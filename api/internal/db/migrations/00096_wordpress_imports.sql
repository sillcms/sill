-- +goose Up
CREATE TABLE IF NOT EXISTS wordpress_import_runs (
    id          uuid PRIMARY KEY,
    mode        text NOT NULL CHECK (mode IN ('scan', 'import')),
    source      text NOT NULL CHECK (source IN ('wxr')),
    source_ref  text NOT NULL,
    filename    text NOT NULL,
    storage_key text NOT NULL UNIQUE,
    sha256      text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes  bigint NOT NULL CHECK (size_bytes >= 0),
    status      text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'scanned', 'succeeded', 'failed')),
    report      jsonb NOT NULL DEFAULT '{}',
    error       text NOT NULL DEFAULT '',
    created_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    started_at  timestamptz,
    finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS wordpress_import_runs_created_by_idx ON wordpress_import_runs (created_by);
CREATE INDEX IF NOT EXISTS wordpress_import_runs_status_idx ON wordpress_import_runs (status);

CREATE TABLE IF NOT EXISTS wordpress_import_checkpoints (
    run_id        uuid PRIMARY KEY REFERENCES wordpress_import_runs (id) ON DELETE CASCADE,
    phase         text NOT NULL,
    offset_bytes  bigint NOT NULL DEFAULT 0 CHECK (offset_bytes >= 0),
    elements_done integer NOT NULL DEFAULT 0 CHECK (elements_done >= 0),
    state         jsonb NOT NULL DEFAULT '{}',
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS wordpress_import_map (
    source_ref   text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('post', 'page', 'custom_post', 'media', 'menu', 'menu_item', 'term', 'author', 'comment')),
    source_id    text NOT NULL,
    target_id    uuid,
    target_type  text NOT NULL DEFAULT '',
    hash         text NOT NULL DEFAULT '',
    first_run_id uuid REFERENCES wordpress_import_runs (id) ON DELETE SET NULL,
    last_run_id  uuid REFERENCES wordpress_import_runs (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_ref, kind, source_id)
);
CREATE INDEX IF NOT EXISTS wordpress_import_map_target_idx ON wordpress_import_map (target_id) WHERE target_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS wordpress_import_map_first_run_idx ON wordpress_import_map (first_run_id);
CREATE INDEX IF NOT EXISTS wordpress_import_map_last_run_idx ON wordpress_import_map (last_run_id);

-- +goose Down
DROP TABLE IF EXISTS wordpress_import_map;
DROP TABLE IF EXISTS wordpress_import_checkpoints;
DROP TABLE IF EXISTS wordpress_import_runs;
