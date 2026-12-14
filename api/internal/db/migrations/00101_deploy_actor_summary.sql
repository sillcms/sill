-- +goose Up
-- A deploy run names the newest change it publishes and who made it. The
-- running row keeps the drained tags and changes in payload until it finishes,
-- so the same River job can recover them after its worker stops.
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS actor_id uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS summary text NOT NULL DEFAULT '';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS job_id bigint;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS payload jsonb;
CREATE INDEX IF NOT EXISTS deploys_actor_id_idx ON deploys (actor_id);
CREATE INDEX IF NOT EXISTS deploys_running_job_id_idx ON deploys (job_id) WHERE status = 'running';

-- The changes waiting for the next deploy run, written in the same transaction
-- as pending_publish_tags. actor_id deliberately has no foreign key: deleting a
-- user must not take part in the deploy pipeline's lock order. The row's actor
-- is copied into deploys only while the user exists, and reads join users.
CREATE TABLE IF NOT EXISTS pending_publish_changes (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL,
    actor_id   uuid,
    summary    text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS pending_publish_changes;
DROP INDEX IF EXISTS deploys_running_job_id_idx;
ALTER TABLE deploys DROP COLUMN IF EXISTS payload;
ALTER TABLE deploys DROP COLUMN IF EXISTS job_id;
ALTER TABLE deploys DROP COLUMN IF EXISTS summary;
DROP INDEX IF EXISTS deploys_actor_id_idx;
ALTER TABLE deploys DROP COLUMN IF EXISTS actor_id;
