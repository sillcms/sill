-- +goose Up
-- A restore skips these tables and River's, so they keep the history of the
-- restore that is running. For the same reason they hold no foreign keys to
-- restored tables: pg_restore --clean could not drop users while one pointed
-- at it.
CREATE TABLE IF NOT EXISTS backups (
    id             uuid PRIMARY KEY,
    kind           text NOT NULL CHECK (kind IN ('manual', 'scheduled', 'pre_restore')),
    status         text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    progress       integer NOT NULL DEFAULT 0,
    file_key       text NOT NULL DEFAULT '',
    size_bytes     bigint NOT NULL DEFAULT 0,
    schema_version bigint NOT NULL DEFAULT 0,
    -- Every applied migration: lower-numbered ones can be applied late.
    schema_versions bigint[] NOT NULL DEFAULT '{}',
    table_counts   jsonb NOT NULL DEFAULT '{}',
    error          text NOT NULL DEFAULT '',
    created_by     uuid,
    created_at     timestamptz NOT NULL DEFAULT now(),
    started_at     timestamptz,
    finished_at    timestamptz,
    expires_at     timestamptz
);

CREATE INDEX IF NOT EXISTS backups_created_idx ON backups (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS backups_expires_idx ON backups (expires_at) WHERE file_key <> '';
CREATE UNIQUE INDEX IF NOT EXISTS backups_one_active_idx ON backups ((true))
    WHERE kind <> 'pre_restore' AND status IN ('queued', 'running');

-- kind 'drill' restores a backup into a scratch database and checks it;
-- kind 'restore' replaces the site's database with the backup.
CREATE TABLE IF NOT EXISTS restore_drills (
    id                 uuid PRIMARY KEY,
    kind               text NOT NULL CHECK (kind IN ('drill', 'restore')),
    backup_id          uuid REFERENCES backups (id) ON DELETE SET NULL,
    pre_restore_backup uuid REFERENCES backups (id) ON DELETE SET NULL,
    status             text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    result             text NOT NULL DEFAULT '' CHECK (result IN ('', 'passed', 'problems', 'failed')),
    stage              text NOT NULL DEFAULT '',
    progress           integer NOT NULL DEFAULT 0,
    tables_checked     integer NOT NULL DEFAULT 0,
    files_checked      integer NOT NULL DEFAULT 0,
    problems           jsonb NOT NULL DEFAULT '[]',
    -- A restore's recovery state: while fenced, API writes are refused and
    -- paused_queues are paused; maintenance_before is the setting to put back.
    fenced             boolean NOT NULL DEFAULT false,
    paused_queues      text[] NOT NULL DEFAULT '{}',
    maintenance_before boolean,
    error              text NOT NULL DEFAULT '',
    created_by         uuid,
    created_at         timestamptz NOT NULL DEFAULT now(),
    started_at         timestamptz,
    finished_at        timestamptz
);

CREATE INDEX IF NOT EXISTS restore_drills_created_idx ON restore_drills (kind, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS restore_drills_backup_idx ON restore_drills (backup_id);
CREATE INDEX IF NOT EXISTS restore_drills_pre_restore_backup_idx ON restore_drills (pre_restore_backup);
CREATE INDEX IF NOT EXISTS restore_drills_fenced_idx ON restore_drills (id) WHERE fenced;
CREATE UNIQUE INDEX IF NOT EXISTS restore_drills_one_restore_idx ON restore_drills ((true))
    WHERE kind = 'restore' AND status IN ('queued', 'running');

-- +goose Down
DROP TABLE IF EXISTS restore_drills;
DROP TABLE IF EXISTS backups;
