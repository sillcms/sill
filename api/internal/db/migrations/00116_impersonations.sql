-- +goose Up
-- One row per "View as" session an administrator starts. The administrator and
-- target ids have no foreign key and the names are copied, so the record
-- outlives either user. session_id is the administrator's own session, which
-- resolves to the target while the row is open.
CREATE TABLE IF NOT EXISTS impersonations (
    id                 uuid PRIMARY KEY,
    administrator_id   uuid NOT NULL,
    administrator_name text NOT NULL,
    target_id          uuid NOT NULL,
    target_name        text NOT NULL,
    reason             text NOT NULL,
    session_id         uuid REFERENCES admin_sessions (id) ON DELETE SET NULL,
    started_at         timestamptz NOT NULL DEFAULT now(),
    ended_at           timestamptz,
    end_cause          text NOT NULL DEFAULT ''
        CHECK (end_cause IN ('', 'exit', 'sign_out', 'timeout', 'target_disabled'))
);
CREATE INDEX IF NOT EXISTS impersonations_session_id_idx ON impersonations (session_id);
CREATE UNIQUE INDEX IF NOT EXISTS impersonations_open_session_idx
    ON impersonations (session_id) WHERE ended_at IS NULL AND session_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS impersonations_started_at_idx ON impersonations (started_at DESC, id DESC);

-- Writes that already record an actor also record the administrator who was
-- viewing as that actor.
ALTER TABLE entry_revisions ADD COLUMN IF NOT EXISTS impersonator_id uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS entry_revisions_impersonator_id_idx ON entry_revisions (impersonator_id);
ALTER TABLE entries ADD COLUMN IF NOT EXISTS updated_by_impersonator uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS entries_updated_by_impersonator_idx ON entries (updated_by_impersonator);
-- Like actor_id on these tables, no foreign key: deleting a user must not take
-- part in the deploy pipeline's lock order.
ALTER TABLE pending_publish_changes ADD COLUMN IF NOT EXISTS impersonator_id uuid;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS impersonator_id uuid;

-- +goose Down
ALTER TABLE deploys DROP COLUMN IF EXISTS impersonator_id;
ALTER TABLE pending_publish_changes DROP COLUMN IF EXISTS impersonator_id;
DROP INDEX IF EXISTS entries_updated_by_impersonator_idx;
ALTER TABLE entries DROP COLUMN IF EXISTS updated_by_impersonator;
DROP INDEX IF EXISTS entry_revisions_impersonator_id_idx;
ALTER TABLE entry_revisions DROP COLUMN IF EXISTS impersonator_id;
DROP TABLE IF EXISTS impersonations;
