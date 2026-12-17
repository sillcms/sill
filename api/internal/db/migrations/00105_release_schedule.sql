-- +goose Up
-- A scheduled release remembers who scheduled it, so the run publishes with
-- that user's rights, and a failed run keeps the reason each entry blocked it.
ALTER TABLE releases ADD COLUMN IF NOT EXISTS scheduled_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS releases_scheduled_by ON releases (scheduled_by);
CREATE INDEX IF NOT EXISTS releases_due ON releases (publish_at) WHERE status = 'scheduled';

ALTER TABLE release_entries ADD COLUMN IF NOT EXISTS failure_reason text NOT NULL DEFAULT '';

-- +goose Down
DROP INDEX IF EXISTS releases_due;
ALTER TABLE release_entries DROP COLUMN IF EXISTS failure_reason;
ALTER TABLE releases DROP COLUMN IF EXISTS scheduled_by;
