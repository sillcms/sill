-- +goose Up
-- Each deploy run records what started it, who, what it covered and, when the
-- static build failed, the page it reached and a short reason safe to show in
-- the admin. actor_id is NULL for runs the system started. Runs recorded
-- before this migration are kind 'unknown': nothing says what started them.
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS actor_id uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'unknown';
ALTER TABLE deploys ALTER COLUMN kind SET DEFAULT 'publish';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS summary text NOT NULL DEFAULT '';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS pages_total integer;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS pages_done integer;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS failed_page text NOT NULL DEFAULT '';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS failure_reason text NOT NULL DEFAULT '';
-- A run is created in the transaction that drains its pending tags and
-- changes, and keeps them in payload until it finishes, so a worker that dies
-- mid-run loses nothing: the job's next attempt finds its running row by
-- job_id and puts the payload back.
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS job_id bigint;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS payload jsonb;
CREATE INDEX IF NOT EXISTS deploys_running_job_id ON deploys (job_id) WHERE status = 'running';
ALTER TABLE deploys DROP CONSTRAINT IF EXISTS deploys_kind_check;
ALTER TABLE deploys ADD CONSTRAINT deploys_kind_check
    CHECK (kind IN ('unknown', 'publish', 'republish', 'hook', 'cache_clear', 'cache_purge'));
CREATE INDEX IF NOT EXISTS deploys_actor_id ON deploys (actor_id);

-- The changes waiting for the next deploy run, written in the same
-- transaction as pending_publish_tags. The run drains them to learn its kind,
-- actor and summary, since the debounced job folds many writes into one run.
CREATE TABLE IF NOT EXISTS pending_publish_changes (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL CHECK (kind IN ('publish', 'republish', 'hook', 'cache_clear', 'cache_purge')),
    actor_id   uuid REFERENCES users (id) ON DELETE SET NULL,
    summary    text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS pending_publish_changes_actor_id ON pending_publish_changes (actor_id);

-- +goose Down
DROP TABLE IF EXISTS pending_publish_changes;
DROP INDEX IF EXISTS deploys_running_job_id;
ALTER TABLE deploys DROP COLUMN IF EXISTS payload;
ALTER TABLE deploys DROP COLUMN IF EXISTS job_id;
DROP INDEX IF EXISTS deploys_actor_id;
ALTER TABLE deploys DROP CONSTRAINT IF EXISTS deploys_kind_check;
ALTER TABLE deploys DROP COLUMN IF EXISTS failure_reason;
ALTER TABLE deploys DROP COLUMN IF EXISTS failed_page;
ALTER TABLE deploys DROP COLUMN IF EXISTS pages_done;
ALTER TABLE deploys DROP COLUMN IF EXISTS pages_total;
ALTER TABLE deploys DROP COLUMN IF EXISTS summary;
ALTER TABLE deploys DROP COLUMN IF EXISTS kind;
ALTER TABLE deploys DROP COLUMN IF EXISTS actor_id;
